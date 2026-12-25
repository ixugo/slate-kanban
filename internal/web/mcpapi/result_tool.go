package mcpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
)

// The first submission and at most three corrections share one budget. A new
// ResultTool must never be constructed merely to retry the same dispatch run.
const ResultToolMaxAttempts = kanban.ValidationGuardAttempts

// ReceiptObservationLimit bounds strict verdict inspection before accepting or rejecting.
const ReceiptObservationLimit = 256 << 10

// ErrResultSchema identifies a malformed model submission, distinct from the
// caller's business validation and operational errors.
var ErrResultSchema = errors.New("submit_result schema mismatch")

// ErrResultValidationTimeout is an operational failure, not a model format error.
var ErrResultValidationTimeout = errors.New("submit_result validation timed out")

var ErrResultValidationInterrupted = errors.New("submit_result validation interrupted before completion")

const resultValidationTimeout = 8 * time.Second

// scopedOperationGate serializes only actual tool operations, never HTTP
// discovery, initialization or subscriptions. A canceled waiter cannot take
// ownership of the capability after cancellation.
type scopedOperationGate chan struct{}

func newScopedOperationGate() scopedOperationGate { return make(chan struct{}, 1) }

func (g scopedOperationGate) acquire(ctx context.Context) (func(), error) {
	if g == nil {
		return func() {}, nil
	}
	select {
	case g <- struct{}{}:
		if err := context.Cause(ctx); err != nil {
			<-g
			return nil, err
		}
		return func() { <-g }, nil
	case <-ctx.Done():
		return nil, context.Cause(ctx)
	}
}

// A caller may stop the run for an operational or permission failure rather
// than invite the model to correct a result. Preserve the original cause for
// errors.Is/As and LastFailure. Returning nil remains equivalent to success.
func StopResultValidation(err error) error {
	if err == nil {
		return nil
	}
	return stoppedResultValidation{err}
}

type stoppedResultValidation struct{ cause error }

func (e stoppedResultValidation) Error() string { return e.cause.Error() }
func (e stoppedResultValidation) Unwrap() error { return e.cause }

// ResultTool stages one validated model receipt in memory with an optional
// caller-owned durable staging hook. It never applies a receipt and is intended
// only for a single desktop run's existing private loopback endpoint. The
// caller remains responsible for checking the lease and atomically committing
// accepted data after the host has finished.
type ResultTool struct {
	acceptance        *acceptanceScope
	fixedAcceptance   func(context.Context) (any, error)
	boundCardID       int64
	taskContext       *scopedTaskContext
	guardEvidence     *scopedGuardEvidence
	reviewRound       int
	mu                sync.Mutex
	serial            scopedOperationGate
	validationTimeout time.Duration
	validating        bool
	sealed            bool
	admitted          bool
	pending           int
	observed          int
	completed         int
	schema            json.RawMessage
	resolved          *jsonschema.Resolved
	legacyResolved    *jsonschema.Resolved
	validate          func(context.Context, json.RawMessage) error
	stageValidated    func(context.Context, json.RawMessage) error
	accepted          json.RawMessage
	acceptedSignal    chan struct{}
	lastRejected      json.RawMessage
	attempts          int
	limit             int
	lastFailure       error
	terminal          bool
	sawFailed         atomic.Bool
}

// NewResultTool publishes the caller's role-specific JSON object schema. The
// callback must implement that role's strict validation without side effects;
// schema validation must occur in this tool handler (rather than the SDK's
// pre-validation) so rejected submissions count toward the same finite budget
// and return their concrete cause to the model. The callback may read state but
// must not recursively submit or acquire the same tool-operation gate.
func NewResultTool(schema json.RawMessage, validate func(context.Context, json.RawMessage) error, maxAttempts ...int) (*ResultTool, error) {
	limit := ResultToolMaxAttempts
	if len(maxAttempts) > 1 || len(maxAttempts) == 1 && (maxAttempts[0] < 0 || maxAttempts[0] > ResultToolMaxAttempts) {
		return nil, errors.New("submit_result attempt budget must be between zero and four")
	}
	if len(maxAttempts) == 1 {
		limit = maxAttempts[0]
	}
	var root jsonschema.Schema
	if json.Unmarshal(schema, &root) != nil || root.Type != "object" || validate == nil {
		return nil, errors.New("submit_result requires an object schema and validator")
	}
	resolved, err := root.Resolve(nil) // No remote schema resolver or default filling.
	if err != nil {
		return nil, fmt.Errorf("invalid submit_result schema: %w", err)
	}
	return &ResultTool{schema: bytes.Clone(schema), resolved: resolved, validate: validate, limit: limit, serial: newScopedOperationGate(), acceptedSignal: make(chan struct{}), validationTimeout: resultValidationTimeout}, nil
}

// NewCompatibleResultTool advertises the compact schema while still accepting
// explicitly versioned legacy receipts according to their original schema.
// Both contracts retain the same bounded SDK validation and attempt budget.
func NewCompatibleResultTool(schema, legacySchema json.RawMessage, validate func(context.Context, json.RawMessage) error, maxAttempts ...int) (*ResultTool, error) {
	tool, err := NewResultTool(schema, validate, maxAttempts...)
	if err != nil {
		return nil, err
	}
	var legacy jsonschema.Schema
	if json.Unmarshal(legacySchema, &legacy) != nil || legacy.Type != "object" {
		return nil, errors.New("legacy submit_result schema must be an object")
	}
	tool.legacyResolved, err = legacy.Resolve(nil)
	if err != nil {
		return nil, err
	}
	return tool, nil
}

// BindCard configures the trusted run-local card before starting the transport.
// A redundant matching card_id is harmless; a foreign card can never be selected.
func (t *ResultTool) BindCard(id int64) { t.boundCardID = id }

// BindReviewRound supplies the claim-fenced round before transport startup.
func (t *ResultTool) BindReviewRound(round int) { t.reviewRound = round }

// StageValidatedReceipt configures a caller-owned private checkpoint before
// transport startup. The hook runs once for a validated candidate, under the
// submit serialization gate, before ACK. It preserves evidence only: a staged
// record is not proof of terminal process completion or permission to apply.
// Failure is operational, not a model-correctable format error.
func (t *ResultTool) StageValidatedReceipt(stage func(context.Context, json.RawMessage) error) {
	t.stageValidated = stage
}

// Accepted returns a copy of the first valid receipt, if one was staged.
func (t *ResultTool) Accepted() (json.RawMessage, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return bytes.Clone(t.accepted), len(t.accepted) != 0
}

// AcceptedSignal closes exactly once after an actual accepted receipt. Native
// process logs cannot trigger it.
func (t *ResultTool) AcceptedSignal() <-chan struct{} { return t.acceptedSignal }

// LastRejected returns only a bounded JSON object rejected by this run's
// validator. This diagnostic is never considered accepted or exposed to MCP.
func (t *ResultTool) LastRejected() json.RawMessage {
	t.mu.Lock()
	defer t.mu.Unlock()
	return bytes.Clone(t.lastRejected)
}

func (t *ResultTool) Attempts() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.attempts
}

// Drain waits for the currently reserved submission to release its serial gate.
// Use a bounded owner context after stopping the transport before consuming
// the final result; observers do not need Drain to read state.
func (t *ResultTool) Drain(ctx context.Context) error {
	if t == nil {
		return nil
	}
	release, err := t.serial.acquire(ctx)
	if err == nil {
		release()
	}
	return err
}

// HasSubmission distinguishes a real admitted request from a legacy host that
// never called submit_result. Ingress is observed before SDK dispatch.
func (t *ResultTool) HasSubmission() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.admitted
}

// Seal closes the admission and staging boundary. Once the host ends, no
// handler still waiting for its SDK/business gate may commit a late receipt.
func (t *ResultTool) Seal() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sealed {
		return
	}
	t.sealed = true
	if len(t.accepted) == 0 && !t.terminal && (t.pending > 0 || t.observed > t.completed || t.admitted && t.attempts == 0) {
		t.terminal = true
		if t.lastFailure != nil {
			t.lastFailure = errors.Join(ErrResultValidationInterrupted, t.lastFailure)
		} else {
			t.lastFailure = ErrResultValidationInterrupted
		}
	}
}

// ObserveRequests sees complete bounded JSON-RPC calls before SDK dispatch.
// It does not intercept discovery, subscriptions, or any other tool.
func (t *ResultTool) ObserveRequests(next http.Handler) http.Handler {
	if t == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Body == nil {
			next.ServeHTTP(w, r)
			return
		}
		const maxBody = ReceiptObservationLimit
		raw, err := io.ReadAll(io.LimitReader(r.Body, maxBody+1))
		r.Body.Close()
		if err != nil {
			var tooBig *http.MaxBytesError
			if errors.As(err, &tooBig) {
				http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			} else {
				http.Error(w, "invalid request body", http.StatusBadRequest)
			}
			return
		}
		if len(raw) > maxBody {
			http.Error(w, "request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		r.Body = io.NopCloser(bytes.NewReader(raw))
		count, failed := observedResultCalls(raw)
		if count == 0 {
			next.ServeHTTP(w, r)
			return
		}
		t.mu.Lock()
		if t.sealed {
			t.mu.Unlock()
			http.Error(w, "submit_result scope is closed", http.StatusConflict)
			return
		}
		t.admitted = true
		t.observed += count
		if failed && len(t.accepted) == 0 && !t.terminal {
			t.sawFailed.Store(true)
		}
		t.mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

// Older MCP protocol versions also accept JSON-RPC batch requests. Count
// each definite result call, not discovery or other tools in the same batch.
func observedResultCalls(raw []byte) (count int, failed bool) {
	raw = bytes.TrimSpace(raw)
	messages := []json.RawMessage{raw}
	if len(raw) > 0 && raw[0] == '[' {
		if jsonv2.Unmarshal(raw, &messages) != nil {
			return 0, false
		}
	}
	for _, message := range messages {
		var envelope struct {
			JSONRPC string `json:"jsonrpc"`
			Method  string `json:"method"`
			Params  struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			} `json:"params"`
		}
		if jsonv2.Unmarshal(message, &envelope) != nil || envelope.JSONRPC != "2.0" || envelope.Method != "tools/call" || envelope.Params.Name != "submit_result" {
			continue
		}
		count++
		failed = failed || ReceiptObservedFailedOutcome(envelope.Params.Arguments)
	}
	return count, failed
}

// ReceiptObservedFailedOutcome reads definite outcomes without numeric conversion.
// A malformed or duplicate-key receipt cannot assert a verdict.
func ReceiptObservedFailedOutcome(raw json.RawMessage) bool {
	if len(raw) > ReceiptObservationLimit || !jsontext.Value(raw).IsValid() {
		return false
	}
	var fields map[string]json.RawMessage
	if jsonv2.Unmarshal(raw, &fields) == nil {
		var outcome string
		if jsonv2.Unmarshal(fields["outcome"], &outcome) == nil && outcome == "failed" {
			return true
		}
		var result map[string]json.RawMessage
		if jsonv2.Unmarshal(fields["result"], &result) == nil &&
			jsonv2.Unmarshal(result["outcome"], &outcome) == nil && outcome == "failed" {
			return true
		}
	}
	return false
}

// Exhausted indicates a terminal rejection or depleted attempt budget.
// The caller should flush the error response and stop the child host rather
// than let an agent spend unbounded turns on rejected submissions.
func (t *ResultTool) Exhausted() bool {
	if t == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.accepted) == 0 && (t.terminal || (!t.validating && t.attempts >= t.limit))
}

// LastError is the concrete last rejection; success clears it.
func (t *ResultTool) LastError() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastErrorLocked()
}

// LastFailure preserves the original error for dispatcher classification. A
// canceled operation is not a malformed model result and must not be retried
// as a correction. The returned error is a read-only diagnostic.
func (t *ResultTool) LastFailure() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.lastFailure
}

func (t *ResultTool) lastErrorLocked() string {
	if t.lastFailure == nil {
		return ""
	}
	return t.lastFailure.Error()
}

// SawFailedOutcome observes an exact failed outcome even when other fields
// fail schema validation. A review validator can reject a later inconsistent
// passing receipt without losing the model's earlier explicit verdict. It may
// be safely called from the validator without waiting on any state lock.
func (t *ResultTool) SawFailedOutcome() bool { return t.sawFailed.Load() }

// Handler exposes just submit_result. Never mount it on a shared or remote
// MCP/API endpoint: its caller must use the per-run local transport gate.
func (t *ResultTool) Handler() http.Handler {
	s := newScopedToolServer()
	t.register(s)
	return t.ObserveRequests(scopedToolHTTP(s))
}

func (t *ResultTool) register(s *mcp.Server, gates ...scopedOperationGate) {
	if t == nil {
		return
	}
	gate := t.serial
	if len(gates) > 0 {
		gate = gates[0]
	}
	t.registerAcceptance(s, gate)
	t.registerFixedAcceptance(s, gate)
	t.registerTaskContext(s, gate)
	t.registerGuardEvidence(s, gate)
	// Use the SDK's raw API: its generic API rejects malformed arguments
	// before the callback, which would circumvent the correction budget.
	s.AddTool(&mcp.Tool{Name: "submit_result", Description: "Stage the final task result using the supplied role schema. Validation errors include the exact reason; correct the result in this conversation, without repeating work or inventing evidence. At most four submissions are permitted. A successful submission is final for this run; it does not move the card.", InputSchema: json.RawMessage(bytes.Clone(t.schema)), Annotations: kindWrite.annotations()}, func(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
		var gate scopedOperationGate
		if len(gates) > 0 {
			gate = gates[0]
		}
		return t.submitWithGate(ctx, req, gate)
	})
}

// submitWithGate reserves one attempt under a short state lock. A single
// context-aware serial gate covers validation; unrelated readers never wait
// for schema parsing, Git or database checks. The optional shared gate keeps
// mutually exclusive business tools (such as review deferral) serialized.
func (t *ResultTool) submit(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	return t.submitWithGate(ctx, req, nil)
}

func (t *ResultTool) submitWithGate(parent context.Context, req *mcp.CallToolRequest, gate scopedOperationGate) (*mcp.CallToolResult, error) {
	failed := req != nil && req.Params != nil && ReceiptObservedFailedOutcome(req.Params.Arguments)
	t.mu.Lock()
	if t.sealed {
		result := t.rejectedLocked()
		t.mu.Unlock()
		return result, nil
	}
	t.admitted = true
	t.pending++
	if failed && len(t.accepted) == 0 && !t.terminal {
		t.sawFailed.Store(true)
	}
	t.mu.Unlock()
	defer func() { t.mu.Lock(); t.pending--; t.completed++; t.mu.Unlock() }()
	ctx, cancel := context.WithTimeoutCause(parent, t.validationTimeout, ErrResultValidationTimeout)
	defer cancel()
	release, err := t.serial.acquire(ctx)
	if err != nil {
		t.mu.Lock()
		defer t.mu.Unlock()
		if stopped := t.rejectedLocked(); stopped != nil {
			return stopped, nil
		}
		// An active submission has its own deadline. A canceled concurrent
		// waiter must not override that submission's eventual verdict.
		if !t.validating {
			t.attempts++ // This call reached the tool, even if its gate was canceled.
			t.lastFailure, t.terminal = err, true
		}
		return t.result(false, err.Error()), nil
	}
	defer release()
	t.mu.Lock()
	if stopped := t.rejectedLocked(); stopped != nil {
		t.mu.Unlock()
		return stopped, nil
	}
	if err := context.Cause(ctx); err != nil {
		t.attempts++
		t.lastFailure, t.terminal = err, true
		result := t.result(false, err.Error())
		t.mu.Unlock()
		return result, nil
	}
	t.attempts++
	t.validating = true
	t.mu.Unlock()

	var raw json.RawMessage
	if req != nil && req.Params != nil {
		raw = bytes.Clone(bytes.TrimSpace(req.Params.Arguments))
	}
	// Capture a failed outcome during strict JSON decoding, independent of
	// other schema fields. Observe it even if another operation is blocking.
	raw, validationErr := t.normalizeBoundCard(raw)
	if validationErr == nil && t.reviewRound > 0 {
		raw, validationErr = NormalizeCompactReviewBlockers(raw, t.reviewRound)
	}
	if validationErr == nil {
		validationErr = t.validateShape(raw)
	}
	if validationErr == nil {
		unblock, gateErr := gate.acquire(ctx)
		if gateErr != nil {
			validationErr = gateErr
		} else {
			defer unblock()
			validationErr = t.validateBounded(ctx, raw)
		}
	}
	if validationErr == nil && t.stageValidated != nil {
		// Do not hold the state mutex across filesystem I/O. A terminal seal or
		// timeout still wins the verdict below; a partial checkpoint is never
		// an approved result. The serial gate prevents another candidate doing so.
		if contextErr := context.Cause(ctx); contextErr != nil {
			validationErr = contextErr
		} else if err := t.stageValidated(ctx, raw); err != nil {
			validationErr = StopResultValidation(err)
		}
	}
	// Deadline can win even if validation returned at the same instant.
	// A worker that ignores its context can only finish its private result
	// channel; only this handler may commit a receipt, and never after timeout.
	t.mu.Lock()
	defer t.mu.Unlock()
	t.validating = false
	if t.sealed {
		return t.rejectedLocked(), nil
	}
	if contextErr := context.Cause(ctx); contextErr != nil {
		validationErr = contextErr
	}
	if validationErr != nil {
		t.lastRejected = nil
		if len(raw) > 0 && len(raw) <= ReceiptObservationLimit && raw[0] == '{' && json.Valid(raw) {
			t.lastRejected = raw
		}
		t.lastFailure = validationErr
		var stopped stoppedResultValidation
		t.terminal = errors.As(validationErr, &stopped) || errors.Is(validationErr, context.Canceled) || errors.Is(validationErr, context.DeadlineExceeded) || errors.Is(validationErr, ErrResultValidationTimeout) || ctx.Err() != nil
		return t.result(false, t.lastErrorLocked()), nil
	}
	t.accepted = raw
	close(t.acceptedSignal)
	t.lastRejected = nil
	t.lastFailure = nil
	return t.result(true, "Result accepted. Finish this run without another submission."), nil
}

// rejectedLocked returns an existing terminal verdict without consuming budget.
func (t *ResultTool) rejectedLocked() *mcp.CallToolResult {
	if len(t.accepted) != 0 {
		return t.result(false, "A result has already been accepted for this run. Do not submit again.")
	}
	if t.terminal {
		return t.result(false, "Receipt validation was interrupted: "+t.lastErrorLocked())
	}
	if t.sealed {
		return t.result(false, "Receipt submission scope is closed.")
	}
	if !t.validating && t.attempts >= t.limit {
		message := "Submission budget exhausted. No result was accepted."
		if t.lastFailure != nil {
			message += " Last error: " + t.lastErrorLocked()
		}
		return t.result(false, message)
	}
	return nil
}

func (t *ResultTool) normalizeBoundCard(raw json.RawMessage) (json.RawMessage, error) {
	if t.boundCardID <= 0 || len(raw) == 0 || len(raw) > ReceiptObservationLimit || raw[0] != '{' {
		return raw, nil
	}
	var fields map[string]json.RawMessage
	if err := jsonv2.Unmarshal(raw, &fields); err != nil {
		return raw, fmt.Errorf("%w: invalid JSON: %v", ErrResultSchema, err)
	}
	value, exists := fields["card_id"]
	if !exists {
		return raw, nil
	}
	var id int64
	if err := json.Unmarshal(value, &id); err != nil || id != t.boundCardID {
		return raw, fmt.Errorf("%w: card_id does not match this bound task; omit card_id", ErrResultSchema)
	}
	delete(fields, "card_id")
	clean, err := json.Marshal(fields)
	return clean, err
}

func (t *ResultTool) validateShape(raw json.RawMessage) error {
	switch {
	case len(raw) > ReceiptObservationLimit:
		return fmt.Errorf("%w: arguments exceed the local transport limit", ErrResultSchema)
	case len(raw) == 0 || raw[0] != '{' || !json.Valid(raw):
		return fmt.Errorf("%w: arguments must be a JSON object matching the role schema", ErrResultSchema)
	}
	var fields map[string]any
	var err error
	if t.legacyResolved != nil {
		fields, err = DecodeReceiptShape(raw)
		if err == nil {
			err = validateReceiptCheckpoints(fields)
		}
	} else {
		err = jsonv2.Unmarshal(raw, &fields)
	}
	if err == nil {
		schema := t.resolved
		if _, ok := fields["version"]; ok && t.legacyResolved != nil {
			schema = t.legacyResolved
		}
		err = schema.Validate(fields)
	}
	if err != nil {
		return fmt.Errorf("%w: %v", ErrResultSchema, err)
	}
	return nil
}

func (t *ResultTool) validateBounded(ctx context.Context, raw json.RawMessage) error {
	if err := context.Cause(ctx); err != nil {
		return err
	}
	// Read-only business validation may be implemented by a context-ignoring
	// dependency. Bound the wait at this layer. At most one such callback
	// can remain in flight per tool: timing out marks the tool terminal.
	done := make(chan error, 1)
	go func() { done <- t.validate(ctx, bytes.Clone(raw)) }()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return context.Cause(ctx)
	}
}

// Called under mu. IsError and the concrete diagnostic must be visible to the
// model as a tool result, not a JSON-RPC protocol error.
func (t *ResultTool) result(accepted bool, message string) *mcp.CallToolResult {
	remaining := t.limit - t.attempts
	if len(t.accepted) > 0 || t.terminal {
		remaining = 0
	}
	if !accepted {
		message = fmt.Sprintf("%s (submission %d/%d; remaining: %d)", message, t.attempts, t.limit, remaining)
	}
	return &mcp.CallToolResult{
		IsError:           !accepted,
		Content:           []mcp.Content{&mcp.TextContent{Text: message}},
		StructuredContent: map[string]any{"accepted": accepted, "attempts": t.attempts, "remaining": remaining, "message": message},
	}
}
