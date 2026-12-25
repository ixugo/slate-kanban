package mcpapi

import (
	"bytes"
	"context"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"slate-kanban/internal/core/kanban"
)

var (
	ErrReceiptFields            = errors.New("invalid receipt fields")
	ErrRuntimeScreenshotMissing = errors.New("required runtime screenshot is missing")
	ErrReceiptSize              = errors.New("receipt exceeds limit")
	ErrReceiptObservationLimit  = errors.New("receipt exceeds safe observation limit; fresh independent verification required")
	ErrUnconfirmedRun           = errors.New("host result could not be confirmed")
)

// ReceiptFormatError identifies only correctable schema/semantic receipt errors.
type ReceiptFormatError struct{ cause error }

func (e *ReceiptFormatError) Error() string { return e.cause.Error() }
func (e *ReceiptFormatError) Unwrap() error { return e.cause }
func formatReceiptError(err error) error    { return &ReceiptFormatError{cause: err} }

// ReceiptReply is the authoritative normalized machine contract and deterministic comment.
type ReceiptReply struct {
	Structured    *StructuredReceipt
	Outcome       string
	Summary       string
	Items         string
	Replies       []kanban.ReworkItem
	DeliveryScope *kanban.DeliveryScope
}

// Canonical v2 receipts retain the established rendering and semantic gates.
// The role-specific wire schema expands to this contract; historical v2
// remains a strictly validated compatibility path. Human prose is not control.
type ReceiptTaskCheck struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}
type RegressionReceipt struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}
type ScreenshotReceipt struct {
	Filename string `json:"filename"`
	Caption  string `json:"caption"`
}
type StructuredReceipt struct {
	Version                   int                    `json:"version"`
	Outcome                   string                 `json:"outcome"`
	Summary                   string                 `json:"summary"`
	FeedbackAckIDs            []int64                `json:"feedback_ack_ids,omitempty"`
	CommitMessage             string                 `json:"commit_message,omitempty"`
	Solution                  string                 `json:"solution"`
	Evidence                  string                 `json:"evidence"`
	Risks                     string                 `json:"risks"`
	Preview                   string                 `json:"preview"`
	TaskItems                 []ReceiptTaskCheck     `json:"task_items"`
	Blockers                  []kanban.ReworkItem    `json:"blockers"`
	Replies                   []kanban.ReworkItem    `json:"replies"`
	ReturnKind                *string                `json:"return_kind"`
	DeliveryScope             *kanban.DeliveryScope  `json:"delivery_scope"`
	Regression                []RegressionReceipt    `json:"regression"`
	Screenshots               []ScreenshotReceipt    `json:"screenshots"`
	Tests                     []kanban.TestReceipt   `json:"tests"`
	Decisions                 []kanban.DecisionReply `json:"decision_replies"`
	DependencyIDs             []int64                `json:"dependency_ids,omitempty"`
	FailureKeys               []string               `json:"failure_keys,omitempty"`
	RootCauseEvidence         string                 `json:"root_cause_evidence,omitempty"`
	RootCauseTestID           string                 `json:"root_cause_test_id,omitempty"`
	ReviewWait                *kanban.ReviewWait     `json:"review_wait,omitempty"`
	RuntimeScreenshotDeferral *string                `json:"runtime_screenshot_deferral"`
}

func LegacyStructuredReceiptSchema(review bool) json.RawMessage {
	outcomes := `["ready","reported","blocked","continue"]`
	roleProperty := `,"feedback_ack_ids":{"type":"array","maxItems":64,"uniqueItems":true,"items":{"type":"integer","minimum":1}},"commit_message":{"type":["string","null"],"description":"Optional one-line conventional Git subject for this development change, e.g. fix: correct cached nickname. Slate commits; invalid or missing subject falls back without blocking."}`
	if review {
		roleProperty = `,"review_wait":{"type":"object","additionalProperties":false,"required":["external_blockers","completed_checks","remaining_local_checks"],"properties":{"external_blockers":{"type":"array","minItems":1,"maxItems":16,"items":{"type":"object","additionalProperties":false,"required":["kind","criterion_ids","check","observed"],"properties":{"kind":{"type":"string","enum":["authorization","physical_environment","external_service","external_dependency"]},"criterion_ids":{"type":"array","maxItems":64,"uniqueItems":true,"items":{"type":"string"}},"check":{"type":"string","minLength":1,"maxLength":500},"observed":{"type":"string","minLength":1,"maxLength":1000}}}},"completed_checks":{"type":"array","maxItems":64,"items":{"type":"object","additionalProperties":false,"required":["criterion_id","evidence"],"properties":{"criterion_id":{"type":"string"},"evidence":{"type":"string","minLength":1,"maxLength":1000},"run_ids":{"type":"array","maxItems":16,"uniqueItems":true,"items":{"type":"string"}}}}},"remaining_local_checks":{"type":"array","maxItems":64,"items":{"type":"string"}}}}`
		outcomes = `["passed","failed","waiting","blocked","continue"]`
	}
	return json.RawMessage(fmt.Sprintf(`{
 "type":"object","additionalProperties":false,
 "required":["version","outcome","summary","solution","evidence","risks","preview","task_items","blockers","replies","return_kind","delivery_scope","regression","screenshots","tests","decision_replies","runtime_screenshot_deferral"],
 "properties":{
 "version":{"type":"integer","enum":[2]},"outcome":{"type":"string","enum":%s},
 "summary":{"type":"string","minLength":1,"maxLength":14000},
 "solution":{"type":"string"},"evidence":{"type":"string"},"risks":{"type":"string"},"preview":{"type":"string"},
 "task_items":{"type":["array","null"],"maxItems":64,"items":{"type":"object","additionalProperties":false,"required":["text","done"],"properties":{"text":{"type":"string","minLength":1,"maxLength":1000},"done":{"type":"boolean"}}}},
 "blockers":{"type":["array","null"],"maxItems":16,"items":{"type":"object","additionalProperties":false,"required":["id","text"],"properties":{"id":{"type":"string"},"text":{"type":"string","minLength":1,"maxLength":1000}}}},
 "replies":{"type":["array","null"],"maxItems":16,"items":{"type":"object","additionalProperties":false,"required":["id","text"],"properties":{"id":{"type":"string"},"text":{"type":"string","minLength":1,"maxLength":1000}}}},
 "return_kind":{"type":["string","null"],"enum":["defect","correction","merge","other",null]},
 "delivery_scope":{"type":["object","null"],"additionalProperties":false,"required":["kind","unverified","follow_up_of","regression_of","verifies"],"properties":{
 "kind":{"type":"string","enum":["prototype","full","limited","integration"]},
 "unverified":{"type":["array","null"],"maxItems":20,"items":{"type":"object","additionalProperties":false,"required":["item","owner"],"properties":{"item":{"type":"string"},"owner":{"type":"string"}}}},
 "follow_up_of":{"type":["array","null"],"uniqueItems":true,"description":"Same-board active task id from get_card/list_cards, never a comment id or own card. Null retains existing links; [] clears.","items":{"type":"integer","minimum":1}},"regression_of":{"type":["array","null"],"uniqueItems":true,"description":"Same-board active task id from get_card/list_cards, never a comment id or own card. Null retains existing links; [] clears.","items":{"type":"integer","minimum":1}},"verifies":{"type":["array","null"],"uniqueItems":true,"description":"Same-board active task id from get_card/list_cards, never a comment id or own card. Null retains existing links; [] clears.","items":{"type":"integer","minimum":1}}}},
 "regression":{"type":["array","null"],"maxItems":64,"items":{"type":"object","additionalProperties":false,"required":["kind","path","reason"],"properties":{"kind":{"type":"string","enum":["file","reuse","not_applicable","auto"]},"path":{"type":"string"},"reason":{"type":"string"}}}},
 "screenshots":{"type":["array","null"],"maxItems":12,"items":{"type":"object","additionalProperties":false,"required":["filename","caption"],"properties":{"filename":{"type":"string","minLength":1,"maxLength":128},"caption":{"type":"string","minLength":1,"maxLength":200}}}},
 "tests":{"type":["array","null"],"maxItems":4,"items":{"type":"object","additionalProperties":false,"required":["id","revision","environment","command","scope","start","end","state","exit","intent","evidence"],"properties":{"id":{"type":"string","minLength":1,"maxLength":48,"pattern":"%[2]s","description":"Unique actual run label (include role); not a UUID with spaces or a sentence."},"revision":{"type":"string","minLength":40,"maxLength":64,"pattern":"%[3]s","description":"Actual full lowercase Git commit SHA (40 or 64 hex characters)."},"environment":{"type":"string","minLength":1,"maxLength":48,"pattern":"%[2]s","description":"Sanitized environment label, e.g. macos-arm64; not a description."},"command":{"type":"string","minLength":1,"maxLength":48,"pattern":"%[2]s","description":"Sanitized command label such as pnpm-test; not the actual shell command, flags or secrets."},"scope":{"type":"string","minLength":1,"maxLength":48,"pattern":"%[2]s","description":"Sanitized test scope label, e.g. preview-regression; not paths or prose."},"start":{"type":"integer"},"end":{"type":"integer"},"state":{"type":"string","enum":["running","passed","failed","interrupted"]},"exit":{"type":"string"},"intent":{"type":"string","enum":["normal","rerun"]},"evidence":{"type":"string","minLength":1,"maxLength":48,"pattern":"%[2]s","description":"Sanitized evidence label, e.g. preview-test-output; actual observed output belongs in top-level evidence."}}}},
 "dependency_ids":{"type":"array","maxItems":20,"uniqueItems":true,"items":{"type":"integer","minimum":1}},
 "failure_keys":{"type":"array","maxItems":16,"items":{"type":"string","minLength":1,"maxLength":128}},
 "root_cause_evidence":{"type":"string","maxLength":1000,"description":"Optional, only actual new root-cause evidence corroborated by root_cause_test_id. Omit both if none; preserve failed verdict."},"root_cause_test_id":{"type":"string","maxLength":48,"description":"Optional actual current-card review server UUID returned by start_acceptance_batch and completed by finish_acceptance_batch (or old start_test_run/finish_test_run), NOT tests[].id. Omit with root_cause_evidence if none; never invent or reuse unrelated tests."},
 "runtime_screenshot_deferral":{"type":["string","null"]},"decision_replies":{"type":["array","null"],"maxItems":20,"items":{"type":"object","additionalProperties":false,"required":["id","text"],"properties":{"id":{"type":"integer"},"text":{"type":"string","minLength":1,"maxLength":1000}}}}
 %[4]s}}`, outcomes, kanban.TestReceiptLabelPattern, kanban.TestReceiptRevisionPattern, roleProperty))
}

// StructuredReceiptSchema advertises only the current role's machine contract.
// A nested, disjoint result union keeps the root an object for output-schema
// hosts. Shared test/screenshot evidence is defined once; progress receipts
// still cannot attach evidence under the existing semantic validator.
func StructuredReceiptSchema(review bool) json.RawMessage {
	var v2 struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(LegacyStructuredReceiptSchema(review), &v2); err != nil {
		panic(err) // static in-process schema
	}
	type object = map[string]any
	properties := object{}
	required := []string{"summary", "result"}
	for _, key := range []string{"summary", "solution", "evidence", "risks", "preview", "screenshots", "tests"} {
		properties[key] = v2.Properties[key]
	}
	branch := func(outcomes []string, fields ...string) object {
		props := object{"outcome": object{"type": "string", "enum": outcomes}}
		for _, field := range fields {
			var spec object
			if err := json.Unmarshal(v2.Properties[field], &spec); err != nil {
				panic(err)
			}
			switch field {
			case "task_items", "blockers":
				spec["type"] = "array"
				spec["minItems"] = 1
			case "return_kind":
				spec["type"] = "string"
				spec["enum"] = []string{"defect", "correction", "merge", "other"}
			case "delivery_scope":
				spec["type"] = "object"
				spec["required"] = []string{"kind"}
			}
			props[field] = spec
		}
		return object{"type": "object", "additionalProperties": false, "required": append([]string{"outcome"}, fields...), "properties": props}
	}
	if review {
		failedBranch := branch([]string{"failed"}, "return_kind", "blockers")
		failedProps := failedBranch["properties"].(object)
		blockerItems := failedProps["blockers"].(object)["items"].(object)
		blockerItems["required"] = []string{"text"}
		blockerItems["properties"].(object)["id"].(object)["description"] = "Slate assigns the review round and sequence. Omit this compatibility field."
		for _, field := range []string{"dependency_ids", "failure_keys", "root_cause_evidence", "root_cause_test_id"} {
			failedProps[field] = v2.Properties[field]
		}
		passBranch := branch([]string{"passed"})
		passProps := passBranch["properties"].(object)
		var legacyRegression object
		if err := json.Unmarshal(v2.Properties["regression"], &legacyRegression); err != nil {
			panic(err)
		}
		legacyRegression["deprecated"] = true
		legacyRegression["description"] = "Historical compatibility only; prefer regression_paths or regression_exemption."
		passProps["regression"] = legacyRegression
		passProps["regression_paths"] = object{"type": "array", "minItems": 1, "maxItems": 64, "uniqueItems": true, "items": object{"type": "string", "minLength": 1, "maxLength": 1024}, "description": "Literal repository-relative test paths actually independently executed. Slate determines changed versus reused from Git. Do not list ordinary implementation files."}
		passProps["regression_exemption"] = object{"type": "string", "minLength": 1, "maxLength": 1000, "description": "Only non-behavioral change; explain why no regression test applies. Mutually exclusive with regression_paths."}
		properties["result"] = object{"anyOf": []object{
			passBranch,
			failedBranch,
			branch([]string{"waiting", "blocked"}, "review_wait"),
			branch([]string{"continue"}),
		}}
	} else {
		completed := branch([]string{"ready", "reported"}, "task_items", "replies", "delivery_scope", "decision_replies", "runtime_screenshot_deferral")
		completed["required"] = []string{"outcome", "task_items", "delivery_scope"}
		completed["properties"].(object)["commit_message"] = v2.Properties["commit_message"]
		completed["properties"].(object)["feedback_ack_ids"] = v2.Properties["feedback_ack_ids"]
		properties["result"] = object{"anyOf": []object{
			completed,
			branch([]string{"blocked", "continue"}),
		}}
	}
	raw, err := json.Marshal(object{"type": "object", "additionalProperties": false, "required": required, "properties": properties})
	if err != nil {
		panic(err)
	}
	return raw
}

// NormalizeCompactReviewBlockers assigns machine-only identities using the
// trusted current review round. Explicit legacy envelopes keep their original
// validation semantics. Business findings and failure keys remain model evidence.
func NormalizeCompactReviewBlockers(raw json.RawMessage, round int) (json.RawMessage, error) {
	if round <= 0 {
		return raw, nil
	}
	var envelope map[string]json.RawMessage
	if err := jsonv2.Unmarshal(raw, &envelope); err != nil {
		return raw, formatReceiptError(err)
	}
	if _, legacy := envelope["version"]; legacy {
		return raw, nil
	}
	var result map[string]json.RawMessage
	if err := jsonv2.Unmarshal(envelope["result"], &result); err != nil {
		return raw, nil // the ordinary shape validator reports malformed results
	}
	var outcome string
	if json.Unmarshal(result["outcome"], &outcome) != nil || outcome != "failed" {
		return raw, nil
	}
	var items []map[string]json.RawMessage
	if err := jsonv2.Unmarshal(result["blockers"], &items); err != nil || len(items) == 0 || len(items) > 16 {
		return raw, nil
	}
	for i, item := range items {
		if item == nil {
			return raw, nil
		}
		if supplied, ok := item["id"]; ok {
			var id string
			if bytes.Equal(bytes.TrimSpace(supplied), []byte("null")) || json.Unmarshal(supplied, &id) != nil {
				return raw, structuredFormat("blocker id must be a string when supplied")
			}
		}
		item["id"], _ = json.Marshal(fmt.Sprintf("R%d-%02d", round, i+1))
	}
	result["blockers"], _ = json.Marshal(items)
	envelope["result"], _ = json.Marshal(result)
	return json.Marshal(envelope)
}

// expandStructuredReceipt validates the compact wire contract and fills only
// version and fields fixed by the selected role/outcome. Explicit legacy v2
// uses its original strict contract. Mixed envelopes are not accepted.
func expandStructuredReceipt(raw []byte, shape any, review bool) ([]byte, error) {
	fields, ok := shape.(map[string]any)
	if !ok {
		return nil, structuredFormat("expected one receipt JSON object")
	}
	if _, legacy := fields["version"]; legacy {
		return raw, nil
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(StructuredReceiptSchema(review), &schema); err != nil {
		return nil, err
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return nil, err
	}
	if err = resolved.Validate(fields); err != nil {
		return nil, structuredFormat(err.Error())
	}
	// Preserve raw integer members for the canonical receipt.
	var original, result map[string]json.RawMessage
	if err := jsonv2.Unmarshal(raw, &original); err != nil {
		return nil, structuredFormat("invalid receipt members")
	}
	if err := jsonv2.Unmarshal(original["result"], &result); err != nil {
		return nil, structuredFormat("invalid outcome members")
	}
	canonical := map[string]json.RawMessage{"version": json.RawMessage("2")}
	for _, key := range []string{"solution", "evidence", "risks", "preview"} {
		canonical[key] = json.RawMessage(`""`)
	}
	for _, key := range []string{"screenshots", "tests"} {
		canonical[key] = json.RawMessage("null")
	}
	// Compact paths are intent, not a claim about the Git diff. Keep the old
	// canonical receipt for transport; only the repository host resolves auto.
	_, paths := result["regression_paths"]
	_, exemption := result["regression_exemption"]
	if paths || exemption {
		if _, legacy := result["regression"]; legacy || paths && exemption {
			return nil, structuredFormat("use exactly one of regression_paths, regression_exemption or legacy regression")
		}
		var entries []RegressionReceipt
		if paths {
			var declared []string
			if err := json.Unmarshal(result["regression_paths"], &declared); err != nil {
				return nil, structuredFormat("invalid regression_paths")
			}
			for i, path := range declared {
				if path == "." || !fs.ValidPath(path) || strings.ContainsAny(path, "\\\x00\r\n") {
					return nil, structuredFormat(fmt.Sprintf("regression_paths[%d]: literal relative test path required", i))
				}
				entries = append(entries, RegressionReceipt{Kind: "auto", Path: path})
			}
		} else {
			var reason string
			if err := json.Unmarshal(result["regression_exemption"], &reason); err != nil {
				return nil, structuredFormat("invalid regression_exemption")
			}
			entries = []RegressionReceipt{{Kind: "not_applicable", Reason: reason}}
		}
		encoded, err := json.Marshal(entries)
		if err != nil {
			return nil, err
		}
		result["regression"] = encoded
		delete(result, "regression_paths")
		delete(result, "regression_exemption")
	}
	for _, key := range []string{"task_items", "blockers", "replies", "return_kind", "delivery_scope", "regression", "decision_replies", "runtime_screenshot_deferral"} {
		canonical[key] = json.RawMessage("null")
	}
	for key, value := range original {
		if key != "result" {
			canonical[key] = value
		}
	}
	for key, value := range result {
		canonical[key] = value
	}
	if rawScope, ok := result["delivery_scope"]; ok {
		var scope map[string]json.RawMessage
		if err := json.Unmarshal(rawScope, &scope); err != nil {
			return nil, structuredFormat("invalid delivery_scope")
		}
		for _, key := range []string{"unverified", "follow_up_of", "regression_of", "verifies"} {
			if _, present := scope[key]; !present {
				scope[key] = json.RawMessage("null")
			}
		}
		encoded, err := json.Marshal(scope)
		if err != nil {
			return nil, err
		}
		canonical["delivery_scope"] = encoded
	}
	return json.Marshal(canonical)
}

// Reject reserved workflow controls anywhere in human text. We render fixed
// legacy labels ourselves after validation; old readers keep working, and
// arbitrary model prose cannot add a hidden test, blocker, decision or verdict.
func reservedReceiptText(text string) bool {
	for _, marker := range []string{"<!--", "-->", "Slate test:", "Slate scope:", "Slate review:", "Slate return:", "Slate decision:", "slate-upload:"} {
		if strings.Contains(strings.ToLower(text), strings.ToLower(marker)) {
			return true
		}
	}
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "运行截图") || strings.HasPrefix(line, "Regression file:") || strings.HasPrefix(line, "Regression reuse:") || strings.HasPrefix(line, "Regression N/A:") {
			return true
		}
		for _, mark := range []string{"- [", "* [", "+ ["} {
			if strings.HasPrefix(line, mark) {
				return true
			}
		}
	}
	return false
}

// A human section must not leave a Markdown fence open over the
// deterministic evidence/preview adapter. Same delimiter semantics as legacy
// core readers; this is structural safety, never a machine outcome parser.
func balancedReceiptFences(text string) bool {
	fence := ""
	for line := range strings.Lines(text) {
		line = strings.TrimSpace(line)
		if fence != "" {
			if strings.HasPrefix(line, fence) && strings.Trim(line, fence[:1]) == "" {
				fence = ""
			}
			continue
		}
		if strings.HasPrefix(line, "```") || strings.HasPrefix(line, "~~~") {
			fence = line[:len(line)-len(strings.TrimLeft(line, line[:1]))]
		}
	}
	return fence == ""
}
func structuredFormat(problem string) error {
	return formatReceiptError(fmt.Errorf("%w: %s", ErrReceiptFields, problem))
}
func safeSingleLine(text string, max int) bool {
	return strings.TrimSpace(text) != "" && utf8.RuneCountInString(text) <= max && !strings.ContainsAny(text, "\r\n\x00") && !reservedReceiptText(text)
}
func validScreenshotName(name string) bool {
	if len(name) < 1 || len(name) > 128 || name == "." || name == ".." {
		return false
	}
	for i, c := range []byte(name) {
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' || (i > 0 && c == '.') {
			continue
		}
		return false
	}
	return true
}

// validateReceiptCheckpoints safely diagnoses known typed fields before regex
// schema validation. The shape decoder has already preserved exact integers.
func validateReceiptCheckpoints(shape map[string]any) error {
	data, ok := shape["tests"]
	if !ok || data == nil {
		return nil
	}
	tests, ok := data.([]any)
	if !ok {
		return structuredFormat("tests: expected an array or null")
	}
	if len(tests) > 4 {
		return structuredFormat("tests: at most four actual checkpoints")
	}
	var problems []string
	for i, value := range tests {
		prefix := fmt.Sprintf("tests[%d]", i)
		fields, ok := value.(map[string]any)
		if !ok {
			problems = append(problems, prefix+": expected a checkpoint object")
			continue
		}
		var test kanban.TestReceipt
		invalid := map[string]bool{}
		for _, field := range []struct {
			name string
			dest *string
		}{
			{"id", &test.ID}, {"revision", &test.Revision}, {"environment", &test.Environment}, {"command", &test.Command}, {"scope", &test.Scope}, {"state", &test.State}, {"exit", &test.Exit}, {"intent", &test.Intent}, {"evidence", &test.Evidence},
		} {
			v, ok := fields[field.name].(string)
			if !ok {
				problems = append(problems, prefix+"."+field.name+": expected a string")
				invalid[field.name] = true
				continue
			}
			*field.dest = v
		}
		for _, field := range []struct {
			name string
			dest *int64
		}{{"start", &test.Start}, {"end", &test.End}} {
			v, ok := fields[field.name].(int64)
			if !ok {
				problems = append(problems, prefix+"."+field.name+": expected integer Unix seconds")
				invalid[field.name] = true
				continue
			}
			*field.dest = v
		}
		for _, problem := range kanban.TestReceiptFieldProblems(test) {
			field, _, _ := strings.Cut(problem, ":")
			if !invalid[field] {
				problems = append(problems, prefix+"."+problem)
			}
		}
	}
	if len(problems) > 0 {
		return structuredFormat(strings.Join(problems, "; "))
	}
	return nil
}

func ParseStructuredReceipt(raw []byte, review bool) (ReceiptReply, error) {
	raw = bytes.TrimSpace(raw)
	// Legal markdown fence transport from non-schema CLIs is compatibility only;
	// schema, not the fence, determines the machine result.
	if bytes.HasPrefix(raw, []byte("`\x60\x60json\n")) && bytes.HasSuffix(raw, []byte("\n`\x60\x60")) {
		raw = raw[8 : len(raw)-4]
	}
	if len(raw) > ReceiptObservationLimit {
		// Cannot safely inspect an unbounded verdict: stop, do not invite
		// receipt-only corrections that could turn unknown evidence into pass.
		return ReceiptReply{}, errors.Join(ErrUnconfirmedRun, ErrReceiptObservationLimit)
	}
	stub := ReceiptReply{}
	if ReceiptObservedFailedOutcome(raw) {
		stub.Outcome = "failed"
	}
	if len(raw) > 64*1024 {
		return stub, errors.Join(ErrUnconfirmedRun, ErrReceiptSize)
	}
	shape, err := DecodeReceiptShape(raw)
	if err != nil {
		return stub, structuredFormat(err.Error())
	}
	// Validate checkpoints before the general schema validator can echo a raw
	// command in a pattern/type diagnostic. Both wire formats use this path.
	if err := validateReceiptCheckpoints(shape); err != nil {
		return stub, err
	}
	canonical, err := expandStructuredReceipt(raw, shape, review)
	if err != nil {
		return stub, err
	}
	shape, err = DecodeReceiptShape(canonical)
	if err != nil {
		return stub, structuredFormat(err.Error())
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(LegacyStructuredReceiptSchema(review), &schema); err != nil {
		return ReceiptReply{}, err
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return ReceiptReply{}, err
	}
	if err = resolved.Validate(shape); err != nil {
		return stub, structuredFormat(err.Error())
	}
	var r StructuredReceipt
	if err := jsonv2.Unmarshal(canonical, &r, jsonv2.RejectUnknownMembers(true)); err != nil {
		// A schema-valid but unrepresentable typed value (e.g. int64
		// overflow) cannot erase an explicitly observed failed verdict.
		return stub, structuredFormat("invalid typed receipt field")
	}
	reply, err := r.Render(review)
	if err != nil && r.Outcome == "failed" {
		reply.Outcome = "failed"
	}
	return reply, err
}

func (r StructuredReceipt) Render(review bool) (ReceiptReply, error) {
	for _, field := range []struct{ name, text string }{{"summary", r.Summary}, {"solution", r.Solution}, {"evidence", r.Evidence}, {"risks", r.Risks}, {"preview", r.Preview}} {
		if !balancedReceiptFences(field.text) {
			return ReceiptReply{}, structuredFormat(field.name + " has an unclosed Markdown code fence")
		}
		if reservedReceiptText(field.text) {
			return ReceiptReply{}, structuredFormat(field.name + " contains reserved machine labels; use the dedicated JSON fields")
		}
		if err := kanban.CheckLocalImages(field.text); err != nil {
			return ReceiptReply{}, structuredFormat(field.name + " contains a local image reference; use screenshots filenames")
		}
	}
	if err := kanban.ValidateRuntimePreviewText(r.Preview); err != nil {
		return ReceiptReply{}, formatReceiptError(err)
	}
	if strings.TrimSpace(r.Summary) == "" {
		return ReceiptReply{}, structuredFormat("summary must describe actual outcome")
	}
	finalDev := r.Outcome == "ready" || r.Outcome == "reported"
	failed := r.Outcome == "failed"
	passed := r.Outcome == "passed"
	if !failed && (len(r.DependencyIDs) > 0 || len(r.FailureKeys) > 0 || r.RootCauseEvidence != "" || r.RootCauseTestID != "") {
		return ReceiptReply{}, structuredFormat("only a failed review may provide failure keys, dependencies or root cause evidence")
	}
	if failed {
		if len(r.FailureKeys) > 0 && len(r.FailureKeys) != len(r.Blockers) {
			return ReceiptReply{}, structuredFormat("failure_keys must contain one stable key per blocker")
		}
		for _, key := range r.FailureKeys {
			if !safeSingleLine(key, 128) {
				return ReceiptReply{}, structuredFormat("failure_keys must be single lines")
			}
		}
		if (r.RootCauseEvidence == "") != (r.RootCauseTestID == "") {
			return ReceiptReply{}, structuredFormat("root_cause_evidence and root_cause_test_id must both be supplied or both omitted; use only a server-timed completed UUID, not tests[].id; preserve the actual failed verdict")
		}
		if r.RootCauseEvidence != "" && !safeSingleLine(r.RootCauseEvidence, 1000) {
			return ReceiptReply{}, structuredFormat("root_cause_evidence must be one concrete single line")
		}
	}
	if r.RuntimeScreenshotDeferral != nil {
		if review || !finalDev || r.DeliveryScope == nil || r.DeliveryScope.Kind != "limited" || !safeSingleLine(*r.RuntimeScreenshotDeferral, 180) {
			return ReceiptReply{}, structuredFormat("runtime_screenshot_deferral requires limited completed development scope and a concrete reason")
		}
	}
	if r.DeliveryScope != nil {
		for _, check := range r.DeliveryScope.Unverified {
			if reservedReceiptText(check.Item) || reservedReceiptText(check.Owner) {
				return ReceiptReply{}, structuredFormat("use runtime_screenshot_deferral rather than a text screenshot marker")
			}
		}
		if r.RuntimeScreenshotDeferral != nil {
			r.DeliveryScope.Unverified = append(r.DeliveryScope.Unverified, kanban.OpenCheck{Item: "运行截图：" + strings.TrimSpace(*r.RuntimeScreenshotDeferral), Owner: "独立审查"})
		}
	}
	if review {
		if len(r.TaskItems) > 0 || len(r.Replies) > 0 || r.DeliveryScope != nil || len(r.Decisions) > 0 {
			return ReceiptReply{}, structuredFormat("review cannot provide development task_items, replies, delivery_scope or decision_replies")
		}
		if failed {
			if r.ReturnKind == nil || len(r.Blockers) == 0 {
				return ReceiptReply{}, structuredFormat("failed requires return_kind and distinct blockers")
			}
			if err := kanban.ValidateReviewBlockerItems(r.Blockers); err != nil {
				return ReceiptReply{}, formatReceiptError(err)
			}
		} else if r.ReturnKind != nil || len(r.Blockers) > 0 {
			return ReceiptReply{}, structuredFormat("only failed may provide blockers and return_kind")
		}
		if !passed && len(r.Regression) > 0 {
			return ReceiptReply{}, structuredFormat("regression declarations are only for passed")
		}
	} else {
		if len(r.Blockers) > 0 || r.ReturnKind != nil || len(r.Regression) > 0 {
			return ReceiptReply{}, structuredFormat("development cannot provide review blockers, return_kind or regression")
		}
		if finalDev {
			if r.DeliveryScope == nil || len(r.TaskItems) == 0 {
				return ReceiptReply{}, structuredFormat("ready/reported require delivery_scope and task_items")
			}
			// A completed development receipt must match the desktop and
			// server's existing finished-checklist gate before acceptance. Do
			// not accept a contradictory ready result and then lose the same
			// native session when the later handoff refuses its incomplete work.
			for i, item := range r.TaskItems {
				if !item.Done {
					return ReceiptReply{}, structuredFormat(fmt.Sprintf("task_items[%d].done is false; ready/reported require only actually completed development items. Do not mark unfinished work done. Use continue/blocked if development is incomplete; only legitimately deferred independent acceptance evidence goes in delivery_scope.unverified (include runtime_screenshot_deferral when required by the card). Correct the receipt without rerunning completed work.", i))
				}
			}
			if err := kanban.ValidateDeliveryScopeCoverage(r.DeliveryScope); err != nil {
				return ReceiptReply{}, formatReceiptError(err)
			}
		} else if r.DeliveryScope != nil || len(r.TaskItems) > 0 || len(r.Decisions) > 0 || len(r.Replies) > 0 {
			return ReceiptReply{}, structuredFormat("blocked/continue must not claim handoff fields")
		}
	}
	if r.ReviewWait != nil {
		if !review || (r.Outcome != "waiting" && r.Outcome != "blocked") {
			return ReceiptReply{}, structuredFormat("review_wait applies only to review waiting/blocked")
		}
		if err := kanban.ValidateReviewWaitShape(r.ReviewWait); err != nil {
			return ReceiptReply{}, formatReceiptError(err)
		}
		for _, b := range r.ReviewWait.ExternalBlockers {
			for _, v := range []string{b.Check, b.Observed} {
				if reservedReceiptText(v) || kanban.CheckLocalImages(v) != nil {
					return ReceiptReply{}, structuredFormat("review_wait external evidence cannot contain machine markers or local image references")
				}
			}
		}
		for _, c := range r.ReviewWait.CompletedChecks {
			if reservedReceiptText(c.Evidence) || kanban.CheckLocalImages(c.Evidence) != nil {
				return ReceiptReply{}, structuredFormat("review_wait completed evidence cannot contain machine markers or local image references")
			}
		}
	}
	if r.Outcome == "continue" && (len(r.Screenshots) > 0 || len(r.Tests) > 0) {
		return ReceiptReply{}, structuredFormat("continue is progress only; preserve evidence for the final receipt")
	}
	// Build the historical UI layout from typed fields. This is a one-way
	// adapter; no arbitrary prose is parsed to determine a workflow field.
	var body strings.Builder
	for _, section := range []struct{ kind, text string }{{"result", r.Summary}, {"solution", r.Solution}, {"evidence", r.Evidence}, {"risks", r.Risks}, {"preview", r.Preview}} {
		// A passing review is separate evidence: Core rejects a new result
		// section when development already supplied run screenshots. Preserve
		// the independent summary text without repeating that machine marker.
		if section.kind != "result" || !review || !passed {
			fmt.Fprintf(&body, "<!-- slate-delivery:%s -->\n", section.kind)
		}
		if section.kind == "evidence" {
			for i, test := range r.Tests {
				line, err := kanban.TestReceiptLine(test)
				if err != nil {
					problems := kanban.TestReceiptFieldProblems(test)
					for j := range problems {
						problems[j] = fmt.Sprintf("tests[%d].%s", i, problems[j])
					}
					if len(problems) > 0 {
						return ReceiptReply{}, structuredFormat(strings.Join(problems, "; "))
					}
					return ReceiptReply{}, formatReceiptError(err)
				}
				body.WriteString(line + "\n")
			}
		}
		if section.kind == "preview" && len(r.Screenshots) > 0 {
			body.WriteString("运行截图\n")
			seen := map[string]bool{}
			for _, shot := range r.Screenshots {
				if !validScreenshotName(shot.Filename) || !safeSingleLine(shot.Caption, 200) || strings.ContainsAny(shot.Caption, "[]") || seen[shot.Filename] {
					return ReceiptReply{}, structuredFormat("screenshots require distinct simple filenames and safe single-line captions")
				}
				seen[shot.Filename] = true
				fmt.Fprintf(&body, "![%s](slate-upload:%s)\n", shot.Caption, shot.Filename)
			}
		}
		body.WriteString(strings.TrimSpace(section.text) + "\n\n")
	}
	var items strings.Builder
	for _, item := range r.TaskItems {
		if !safeSingleLine(item.Text, 1000) {
			return ReceiptReply{}, structuredFormat("task_items text must be a single nonempty line without machine markers")
		}
		check := " "
		if item.Done {
			check = "x"
		}
		fmt.Fprintf(&items, "- [%s] %s\n", check, item.Text)
	}
	for _, b := range r.Blockers {
		if reservedReceiptText(b.Text) {
			return ReceiptReply{}, structuredFormat("blocker text contains a reserved marker")
		}
	}
	for _, b := range r.Replies {
		if reservedReceiptText(b.Text) {
			return ReceiptReply{}, structuredFormat("reply text contains a reserved marker")
		}
	}
	for _, b := range r.Decisions {
		if reservedReceiptText(b.Text) {
			return ReceiptReply{}, structuredFormat("decision text contains a reserved marker")
		}
	}
	for _, v := range r.Regression {
		switch v.Kind {
		case "file", "reuse", "auto":
			if v.Path == "." || !fs.ValidPath(v.Path) || strings.ContainsAny(v.Path, "\\\x00\r\n") || v.Reason != "" {
				return ReceiptReply{}, structuredFormat("regression file/reuse requires a literal relative path and empty reason")
			}
			if v.Kind == "auto" {
				if strings.TrimSpace(r.Evidence) == "" {
					return ReceiptReply{}, structuredFormat("evidence: describe the actual independent regression executions and observed results")
				}
				// Do not render guessed machine classification. The Git host
				// appends the evidence after validating the task-only range.
				continue
			}
			key := "Regression file"
			if v.Kind == "reuse" {
				key = "Regression reuse"
			}
			fmt.Fprintf(&items, "%s: %s\n", key, v.Path)
		case "not_applicable":
			if v.Path != "" || !safeSingleLine(v.Reason, 1000) || len(r.Regression) != 1 {
				return ReceiptReply{}, structuredFormat("not_applicable requires one reason and no path")
			}
			fmt.Fprintf(&items, "Regression N/A: %s\n", v.Reason)
		default:
			return ReceiptReply{}, structuredFormat("invalid regression kind")
		}
	}
	if r.ReviewWait != nil {
		body.WriteString(kanban.ReviewWaitSummary(r.ReviewWait))
	}
	if utf8.RuneCountInString(body.String()) > 14000 || utf8.RuneCountInString(items.String()) > 6000 {
		return ReceiptReply{}, errors.Join(ErrUnconfirmedRun, ErrReceiptSize)
	}
	if len(r.Replies) == 0 {
		r.Replies = nil
	}
	return ReceiptReply{Outcome: r.Outcome, Summary: strings.TrimSpace(body.String()), Items: strings.TrimSpace(items.String()), Replies: r.Replies, DeliveryScope: r.DeliveryScope, Structured: &r}, nil
}

// Validate only the shape of effective scope IDs here. The transaction still
// checks actual same-board membership/visibility and archival state.
func validateReceiptScopeIDs(scope *kanban.DeliveryScope, card *kanban.CardDetail) error {
	if err := kanban.ValidateDeliveryScopeLinkShape(card.Card, scope); err != nil {
		return formatReceiptError(err)
	}
	return nil
}

// ValidateStructuredScopeLinks verifies same-board live card IDs while the
// original receipt session is alive, without mutating anything. Storage errors
// remain operational failures, not correctable receipt formatting.
func ValidateStructuredScopeLinks(ctx context.Context, core interface {
	ValidateDeliveryScopeLinks(context.Context, *kanban.CardDetail, *kanban.DeliveryScope) error
}, reply ReceiptReply, expected *kanban.CardDetail, review bool) error {
	if review || (reply.Outcome != "ready" && reply.Outcome != "reported") {
		return nil
	}
	err := core.ValidateDeliveryScopeLinks(ctx, expected, reply.DeliveryScope)
	if errors.Is(err, kanban.ErrInvalidInput) {
		return formatReceiptError(err)
	}
	return err
}

// ValidateStructuredRootCauseProof validates only explicitly requested loop
// reset evidence. First failures and ordinary failed receipts may omit both
// optional fields; no proof is manufactured or ignored.
func ValidateStructuredRootCauseProof(ctx context.Context, core interface {
	ValidateReviewRootCauseProof(context.Context, kanban.Actor, *kanban.CardDetail, string, string) error
}, actor kanban.Actor, reply ReceiptReply, expected *kanban.CardDetail, review bool) error {
	if !review || reply.Outcome != "failed" || reply.Structured == nil {
		return nil
	}
	r := reply.Structured
	if r.RootCauseEvidence == "" && r.RootCauseTestID == "" {
		return nil
	}
	err := core.ValidateReviewRootCauseProof(ctx, actor, expected, r.RootCauseEvidence, r.RootCauseTestID)
	if errors.Is(err, kanban.ErrInvalidInput) {
		return formatReceiptError(err)
	}
	return err
}

func ValidateStructuredAgainstCard(reply ReceiptReply, expected *kanban.CardDetail, review bool) error {
	if reply.Structured == nil {
		return structuredFormat("submit_result or the final role-specific JSON object is required")
	}
	r := reply.Structured
	if review && (reply.Outcome == "waiting" || reply.Outcome == "blocked") {
		if err := kanban.ValidateReviewWaitShape(r.ReviewWait); err != nil {
			return formatReceiptError(err)
		}
	}
	for _, id := range r.DependencyIDs {
		if id == expected.ID {
			return structuredFormat("dependency_ids must not include this card")
		}
	}
	if err := kanban.ValidateTestReceiptLines(reply.Summary, expected.Comments...); err != nil {
		return formatReceiptError(err)
	}
	if !review && (reply.Outcome == "ready" || reply.Outcome == "reported") {
		if err := validateReceiptScopeIDs(r.DeliveryScope, expected); err != nil {
			return err
		}
		if err := kanban.ValidateDevelopmentReworkReplies(expected.Comments, reply.Summary, r.Replies); err != nil {
			return formatReceiptError(err)
		}
		decisions := r.Decisions
		if decisions == nil {
			decisions = []kanban.DecisionReply{}
		}
		if err := kanban.ValidateDecisionReplies(expected.Comments, decisions); err != nil {
			return formatReceiptError(err)
		}
		if (expected.EvidenceType == "backend" || expected.EvidenceType == "cli" || expected.EvidenceType == "config" || expected.EvidenceType == "docs" || expected.EvidenceType == "mixed") && (strings.TrimSpace(r.Evidence) == "" || strings.EqualFold(strings.TrimSpace(r.Evidence), "N/A") || strings.TrimSpace(r.Evidence) == "不适用" || strings.TrimSpace(r.Evidence) == "未提供") {
			return structuredFormat("evidence must contain actual observed validation, or report a real blocker")
		}
	}
	// A passed explicit visual review cannot hand off without its own current
	// runtime screenshot. Reject the missing field before publishing so the
	// original native session can supply actual evidence. File validity,
	// freshness and the final transactional Core screenshot gate still apply.
	if review && reply.Outcome == "passed" && kanban.RequiresRuntimeScreenshots(expected.EvidenceType) && len(r.Screenshots) == 0 {
		return formatReceiptError(fmt.Errorf("%w: %w: screenshots must reference new actual runtime evidence for the current independent review. If already captured, stage the actual existing image and correct only screenshots. If the runtime check has not been performed, return continue for only that missing check; if genuinely externally blocked, report waiting with actual external evidence. Do not invent a screenshot or repeat completed tests/build", ErrReceiptFields, ErrRuntimeScreenshotMissing))
	}
	if review && reply.Outcome == "passed" && strings.TrimSpace(r.Evidence) == "" {
		return structuredFormat("passed requires actual independent verification evidence")
	}
	return nil
}

// RegressionLines renders the repository host's verified classifications.
func RegressionLines(entries []RegressionReceipt) string {
	var lines strings.Builder
	for _, entry := range entries {
		switch entry.Kind {
		case "file":
			fmt.Fprintf(&lines, "Regression file: %s\n", entry.Path)
		case "reuse":
			fmt.Fprintf(&lines, "Regression reuse: %s\n", entry.Path)
		case "not_applicable":
			fmt.Fprintf(&lines, "Regression N/A: %s\n", entry.Reason)
		}
	}
	return strings.TrimSpace(lines.String())
}
