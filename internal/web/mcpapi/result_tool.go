package mcpapi

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"net/http"
	"sync"
	"sync/atomic"

	"github.com/google/jsonschema-go/jsonschema"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// The first submission and at most three corrections share one budget. A new
// ResultTool must never be constructed merely to retry the same dispatch run.
const ResultToolMaxAttempts = 4

// ErrResultSchema identifies a malformed model submission, distinct from the
// caller's business validation and operational errors.
var ErrResultSchema = errors.New("submit_result schema mismatch")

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

// ResultTool stages one validated model receipt in memory. It has no card or
// repository capabilities, does not persist or apply a receipt, and is intended
// only for a single desktop run's existing private loopback endpoint. The
// caller remains responsible for checking the lease and atomically committing
// accepted data after the host has finished.
type ResultTool struct {
	mu          sync.Mutex
	schema      json.RawMessage
	resolved    *jsonschema.Resolved
	validate    func(context.Context, json.RawMessage) error
	accepted    json.RawMessage
	attempts    int
	limit       int
	lastFailure error
	terminal    bool
	sawFailed   atomic.Bool
}

// NewResultTool publishes the caller's role-specific JSON object schema. The
// callback must implement that role's strict validation without side effects;
// schema validation must occur in this tool handler (rather than the SDK's
// pre-validation) so rejected submissions count toward the same finite budget
// and return their concrete cause to the model. Do not reenter ResultTool from
// the callback, which is deliberately serialized with all submissions.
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
	return &ResultTool{schema: bytes.Clone(schema), resolved: resolved, validate: validate, limit: limit}, nil
}

// Accepted returns a copy of the first valid receipt, if one was staged.
func (t *ResultTool) Accepted() (json.RawMessage, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return bytes.Clone(t.accepted), len(t.accepted) != 0
}

func (t *ResultTool) Attempts() int {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.attempts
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
	return len(t.accepted) == 0 && (t.terminal || t.attempts >= t.limit)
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
// passing receipt without losing the model's earlier explicit verdict. Unlike
// the locked accessors, this method may safely be called from the validator.
func (t *ResultTool) SawFailedOutcome() bool { return t.sawFailed.Load() }

// Handler exposes just submit_result. Never mount it on a shared or remote
// MCP/API endpoint: its caller must use the per-run local transport gate.
func (t *ResultTool) Handler() http.Handler {
	s := mcp.NewServer(&mcp.Implementation{Name: "slate", Version: "1"}, nil)
	t.register(s)
	return mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return s }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
}

func (t *ResultTool) register(s *mcp.Server) {
	if t == nil {
		return
	}
	// Use the SDK's raw API: its generic API rejects malformed arguments
	// before the callback, which would circumvent the correction budget.
	s.AddTool(&mcp.Tool{Name: "submit_result", Description: "Stage the final task result using the supplied role schema. Validation errors include the exact reason; correct the result in this conversation, without repeating work or inventing evidence. At most four submissions are permitted. A successful submission is final for this run; it does not move the card.", InputSchema: json.RawMessage(bytes.Clone(t.schema)), Annotations: kindWrite.annotations()}, t.submit)
}

func (t *ResultTool) submit(ctx context.Context, req *mcp.CallToolRequest) (*mcp.CallToolResult, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if len(t.accepted) != 0 {
		return t.result(false, "A result has already been accepted for this run. Do not submit again."), nil
	}
	if t.terminal {
		return t.result(false, "Receipt validation was interrupted: "+t.lastErrorLocked()), nil
	}
	if t.attempts >= t.limit {
		message := "Submission budget exhausted. No result was accepted."
		if t.lastFailure != nil {
			message += " Last error: " + t.lastErrorLocked()
		}
		return t.result(false, message), nil
	}
	if err := ctx.Err(); err != nil {
		t.lastFailure, t.terminal = err, true
		return t.result(false, err.Error()), nil
	}
	t.attempts++
	var raw json.RawMessage
	if req != nil && req.Params != nil {
		raw = req.Params.Arguments
	}
	raw = bytes.TrimSpace(raw)
	var err error
	switch {
	case len(raw) > 256<<10:
		err = fmt.Errorf("%w: arguments exceed the local transport limit", ErrResultSchema)
	case len(raw) == 0 || raw[0] != '{' || !json.Valid(raw):
		err = fmt.Errorf("%w: arguments must be a JSON object matching the role schema", ErrResultSchema)
	default:
		var fields map[string]any
		if err = jsonv2.Unmarshal(raw, &fields); err == nil {
			if outcome, ok := fields["outcome"].(string); ok && outcome == "failed" {
				t.sawFailed.Store(true)
			}
			err = t.resolved.Validate(fields)
		}
		if err != nil {
			err = fmt.Errorf("%w: %v", ErrResultSchema, err)
			break
		}
		// Preserve the original received object for the caller. A validator may
		// decode/normalize its private copy but cannot mutate the staged bytes.
		err = t.validate(ctx, bytes.Clone(raw))
	}
	if ctxErr := ctx.Err(); ctxErr != nil {
		err = ctxErr
	}
	if err != nil {
		t.lastFailure = err
		var stopped stoppedResultValidation
		t.terminal = errors.As(err, &stopped) || errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded)
		return t.result(false, t.lastErrorLocked()), nil
	}
	t.accepted = bytes.Clone(raw)
	t.lastFailure = nil
	return t.result(true, "Result accepted. Finish this run without another submission."), nil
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
