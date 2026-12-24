package desktop

import (
	"bytes"
	"encoding/json"
	jsonv2 "encoding/json/v2"
	"errors"
	"fmt"
	"io/fs"
	"strings"
	"unicode/utf8"

	"github.com/google/jsonschema-go/jsonschema"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

// Canonical v2 receipts retain the established rendering and semantic gates.
// The role-specific wire schema expands to this contract; historical v2
// remains a strictly validated compatibility path. Human prose is not control.
type taskCheck struct {
	Text string `json:"text"`
	Done bool   `json:"done"`
}
type regressionReceipt struct {
	Kind   string `json:"kind"`
	Path   string `json:"path"`
	Reason string `json:"reason"`
}
type screenshotReceipt struct {
	Filename string `json:"filename"`
	Caption  string `json:"caption"`
}
type structuredDispatchReceipt struct {
	Version                   int                    `json:"version"`
	Outcome                   string                 `json:"outcome"`
	Summary                   string                 `json:"summary"`
	Solution                  string                 `json:"solution"`
	Evidence                  string                 `json:"evidence"`
	Risks                     string                 `json:"risks"`
	Preview                   string                 `json:"preview"`
	TaskItems                 []taskCheck            `json:"task_items"`
	Blockers                  []kanban.ReworkItem    `json:"blockers"`
	Replies                   []kanban.ReworkItem    `json:"replies"`
	ReturnKind                *string                `json:"return_kind"`
	DeliveryScope             *kanban.DeliveryScope  `json:"delivery_scope"`
	Regression                []regressionReceipt    `json:"regression"`
	Screenshots               []screenshotReceipt    `json:"screenshots"`
	Tests                     []kanban.TestReceipt   `json:"tests"`
	Decisions                 []kanban.DecisionReply `json:"decision_replies"`
	RuntimeScreenshotDeferral *string                `json:"runtime_screenshot_deferral"`
}

func legacyStructuredReceiptSchema(review bool) json.RawMessage {
	outcomes := `["ready","reported","blocked","continue"]`
	if review {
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
 "follow_up_of":{"type":["array","null"],"uniqueItems":true,"items":{"type":"integer","minimum":1}},"regression_of":{"type":["array","null"],"uniqueItems":true,"items":{"type":"integer","minimum":1}},"verifies":{"type":["array","null"],"uniqueItems":true,"items":{"type":"integer","minimum":1}}}},
 "regression":{"type":["array","null"],"maxItems":64,"items":{"type":"object","additionalProperties":false,"required":["kind","path","reason"],"properties":{"kind":{"type":"string","enum":["file","reuse","not_applicable"]},"path":{"type":"string"},"reason":{"type":"string"}}}},
 "screenshots":{"type":["array","null"],"maxItems":12,"items":{"type":"object","additionalProperties":false,"required":["filename","caption"],"properties":{"filename":{"type":"string","minLength":1,"maxLength":128},"caption":{"type":"string","minLength":1,"maxLength":200}}}},
 "tests":{"type":["array","null"],"maxItems":4,"items":{"type":"object","additionalProperties":false,"required":["id","revision","environment","command","scope","start","end","state","exit","intent","evidence"],"properties":{"id":{"type":"string"},"revision":{"type":"string"},"environment":{"type":"string"},"command":{"type":"string"},"scope":{"type":"string"},"start":{"type":"integer"},"end":{"type":"integer"},"state":{"type":"string","enum":["running","passed","failed","interrupted"]},"exit":{"type":"string"},"intent":{"type":"string","enum":["normal","rerun"]},"evidence":{"type":"string"}}}},
 "runtime_screenshot_deferral":{"type":["string","null"]},"decision_replies":{"type":["array","null"],"maxItems":20,"items":{"type":"object","additionalProperties":false,"required":["id","text"],"properties":{"id":{"type":"integer"},"text":{"type":"string","minLength":1,"maxLength":1000}}}}
 }}`, outcomes))
}

// structuredReceiptSchema advertises only the current role's machine contract.
// A nested, disjoint result union keeps the root an object for output-schema
// hosts. Shared test/screenshot evidence is defined once; progress receipts
// still cannot attach evidence under the existing semantic validator.
func structuredReceiptSchema(review bool) json.RawMessage {
	var v2 struct {
		Properties map[string]json.RawMessage `json:"properties"`
	}
	if err := json.Unmarshal(legacyStructuredReceiptSchema(review), &v2); err != nil {
		panic(err) // static in-process schema
	}
	type object = map[string]any
	properties := object{}
	required := []string{"summary", "solution", "evidence", "risks", "preview", "screenshots", "tests", "result"}
	for _, key := range required[:7] {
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
			}
			props[field] = spec
		}
		return object{"type": "object", "additionalProperties": false, "required": append([]string{"outcome"}, fields...), "properties": props}
	}
	if review {
		properties["result"] = object{"anyOf": []object{
			branch([]string{"passed"}, "regression"),
			branch([]string{"failed"}, "return_kind", "blockers"),
			branch([]string{"waiting", "blocked", "continue"}),
		}}
	} else {
		properties["result"] = object{"anyOf": []object{
			branch([]string{"ready", "reported"}, "task_items", "replies", "delivery_scope", "decision_replies", "runtime_screenshot_deferral"),
			branch([]string{"blocked", "continue"}),
		}}
	}
	raw, err := json.Marshal(object{"type": "object", "additionalProperties": false, "required": required, "properties": properties})
	if err != nil {
		panic(err)
	}
	return raw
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
	if err := json.Unmarshal(structuredReceiptSchema(review), &schema); err != nil {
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
	return newFormatError(fmt.Errorf("%w: %s", errReceiptFields, problem))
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

func parseStructuredReceipt(raw []byte, review bool) (dispatchReply, error) {
	raw = bytes.TrimSpace(raw)
	// Legal markdown fence transport from non-schema CLIs is compatibility only;
	// schema, not the fence, determines the machine result.
	if bytes.HasPrefix(raw, []byte("`\x60\x60json\n")) && bytes.HasSuffix(raw, []byte("\n`\x60\x60")) {
		raw = raw[8 : len(raw)-4]
	}
	if len(raw) > mcpapi.ReceiptObservationLimit {
		// Cannot safely inspect an unbounded verdict: stop, do not invite
		// receipt-only corrections that could turn unknown evidence into pass.
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errReceiptObservationLimit)
	}
	stub := dispatchReply{}
	if mcpapi.ReceiptObservedFailedOutcome(raw) {
		stub.Outcome = "failed"
	}
	if len(raw) > 64*1024 {
		return stub, errors.Join(errUnconfirmedRun, errReceiptSize)
	}
	shape, err := mcpapi.DecodeReceiptShape(raw)
	if err != nil {
		return stub, structuredFormat(err.Error())
	}
	canonical, err := expandStructuredReceipt(raw, shape, review)
	if err != nil {
		return stub, err
	}
	shape, err = mcpapi.DecodeReceiptShape(canonical)
	if err != nil {
		return stub, structuredFormat(err.Error())
	}
	var schema jsonschema.Schema
	if err := json.Unmarshal(legacyStructuredReceiptSchema(review), &schema); err != nil {
		return dispatchReply{}, err
	}
	resolved, err := schema.Resolve(nil)
	if err != nil {
		return dispatchReply{}, err
	}
	if err = resolved.Validate(shape); err != nil {
		return stub, structuredFormat(err.Error())
	}
	var r structuredDispatchReceipt
	if err := jsonv2.Unmarshal(canonical, &r, jsonv2.RejectUnknownMembers(true)); err != nil {
		// A schema-valid but unrepresentable typed value (e.g. int64
		// overflow) cannot erase an explicitly observed failed verdict.
		return stub, structuredFormat("invalid typed receipt field")
	}
	reply, err := r.render(review)
	if err != nil && r.Outcome == "failed" {
		reply.Outcome = "failed"
	}
	return reply, err
}

func (r structuredDispatchReceipt) render(review bool) (dispatchReply, error) {
	for _, field := range []struct{ name, text string }{{"summary", r.Summary}, {"solution", r.Solution}, {"evidence", r.Evidence}, {"risks", r.Risks}, {"preview", r.Preview}} {
		if !balancedReceiptFences(field.text) {
			return dispatchReply{}, structuredFormat(field.name + " has an unclosed Markdown code fence")
		}
		if reservedReceiptText(field.text) {
			return dispatchReply{}, structuredFormat(field.name + " contains reserved machine labels; use the dedicated JSON fields")
		}
		if err := kanban.CheckLocalImages(field.text); err != nil {
			return dispatchReply{}, structuredFormat(field.name + " contains a local image reference; use screenshots filenames")
		}
	}
	if err := kanban.ValidateRuntimePreviewText(r.Preview); err != nil {
		return dispatchReply{}, newFormatError(err)
	}
	if strings.TrimSpace(r.Summary) == "" {
		return dispatchReply{}, structuredFormat("summary must describe actual outcome")
	}
	finalDev := r.Outcome == outcomeReady || r.Outcome == outcomeReported
	failed := r.Outcome == "failed"
	passed := r.Outcome == "passed"
	if r.RuntimeScreenshotDeferral != nil {
		if review || !finalDev || r.DeliveryScope == nil || r.DeliveryScope.Kind != "limited" || !safeSingleLine(*r.RuntimeScreenshotDeferral, 180) {
			return dispatchReply{}, structuredFormat("runtime_screenshot_deferral requires limited completed development scope and a concrete reason")
		}
	}
	if r.DeliveryScope != nil {
		for _, check := range r.DeliveryScope.Unverified {
			if reservedReceiptText(check.Item) || reservedReceiptText(check.Owner) {
				return dispatchReply{}, structuredFormat("use runtime_screenshot_deferral rather than a text screenshot marker")
			}
		}
		if r.RuntimeScreenshotDeferral != nil {
			r.DeliveryScope.Unverified = append(r.DeliveryScope.Unverified, kanban.OpenCheck{Item: "运行截图：" + strings.TrimSpace(*r.RuntimeScreenshotDeferral), Owner: "独立审查"})
		}
	}
	if review {
		if len(r.TaskItems) > 0 || len(r.Replies) > 0 || r.DeliveryScope != nil || len(r.Decisions) > 0 {
			return dispatchReply{}, structuredFormat("review cannot provide development task_items, replies, delivery_scope or decision_replies")
		}
		if failed {
			if r.ReturnKind == nil || len(r.Blockers) == 0 {
				return dispatchReply{}, structuredFormat("failed requires return_kind and distinct blockers")
			}
			if err := kanban.ValidateReviewBlockerItems(r.Blockers); err != nil {
				return dispatchReply{}, newFormatError(err)
			}
		} else if r.ReturnKind != nil || len(r.Blockers) > 0 {
			return dispatchReply{}, structuredFormat("only failed may provide blockers and return_kind")
		}
		if !passed && len(r.Regression) > 0 {
			return dispatchReply{}, structuredFormat("regression declarations are only for passed")
		}
	} else {
		if len(r.Blockers) > 0 || r.ReturnKind != nil || len(r.Regression) > 0 {
			return dispatchReply{}, structuredFormat("development cannot provide review blockers, return_kind or regression")
		}
		if finalDev {
			if r.DeliveryScope == nil || len(r.TaskItems) == 0 {
				return dispatchReply{}, structuredFormat("ready/reported require delivery_scope and task_items")
			}
			if err := kanban.ValidateDeliveryScopeCoverage(r.DeliveryScope); err != nil {
				return dispatchReply{}, newFormatError(err)
			}
		} else if r.DeliveryScope != nil || len(r.TaskItems) > 0 || len(r.Decisions) > 0 || len(r.Replies) > 0 {
			return dispatchReply{}, structuredFormat("blocked/continue must not claim handoff fields")
		}
	}
	if r.Outcome == outcomeContinue && (len(r.Screenshots) > 0 || len(r.Tests) > 0) {
		return dispatchReply{}, structuredFormat("continue is progress only; preserve evidence for the final receipt")
	}
	// Build the historical UI layout from typed fields. This is a one-way
	// adapter; no arbitrary prose is parsed to determine a workflow field.
	var body strings.Builder
	for _, section := range []struct{ kind, text string }{{"result", r.Summary}, {"solution", r.Solution}, {"evidence", r.Evidence}, {"risks", r.Risks}, {"preview", r.Preview}} {
		fmt.Fprintf(&body, "<!-- slate-delivery:%s -->\n", section.kind)
		if section.kind == "evidence" {
			for _, test := range r.Tests {
				line, err := kanban.TestReceiptLine(test)
				if err != nil {
					return dispatchReply{}, newFormatError(err)
				}
				body.WriteString(line + "\n")
			}
		}
		if section.kind == "preview" && len(r.Screenshots) > 0 {
			body.WriteString("运行截图\n")
			seen := map[string]bool{}
			for _, shot := range r.Screenshots {
				if !validScreenshotName(shot.Filename) || !safeSingleLine(shot.Caption, 200) || strings.ContainsAny(shot.Caption, "[]") || seen[shot.Filename] {
					return dispatchReply{}, structuredFormat("screenshots require distinct simple filenames and safe single-line captions")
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
			return dispatchReply{}, structuredFormat("task_items text must be a single nonempty line without machine markers")
		}
		check := " "
		if item.Done {
			check = "x"
		}
		fmt.Fprintf(&items, "- [%s] %s\n", check, item.Text)
	}
	for _, b := range r.Blockers {
		if reservedReceiptText(b.Text) {
			return dispatchReply{}, structuredFormat("blocker text contains a reserved marker")
		}
	}
	for _, b := range r.Replies {
		if reservedReceiptText(b.Text) {
			return dispatchReply{}, structuredFormat("reply text contains a reserved marker")
		}
	}
	for _, b := range r.Decisions {
		if reservedReceiptText(b.Text) {
			return dispatchReply{}, structuredFormat("decision text contains a reserved marker")
		}
	}
	for _, v := range r.Regression {
		switch v.Kind {
		case "file", "reuse":
			if v.Path == "." || !fs.ValidPath(v.Path) || strings.ContainsAny(v.Path, "\\\x00\r\n") || v.Reason != "" {
				return dispatchReply{}, structuredFormat("regression file/reuse requires a literal relative path and empty reason")
			}
			key := "Regression file"
			if v.Kind == "reuse" {
				key = "Regression reuse"
			}
			fmt.Fprintf(&items, "%s: %s\n", key, v.Path)
		case "not_applicable":
			if v.Path != "" || !safeSingleLine(v.Reason, 1000) || len(r.Regression) != 1 {
				return dispatchReply{}, structuredFormat("not_applicable requires one reason and no path")
			}
			fmt.Fprintf(&items, "Regression N/A: %s\n", v.Reason)
		default:
			return dispatchReply{}, structuredFormat("invalid regression kind")
		}
	}
	if utf8.RuneCountInString(body.String()) > 14000 || utf8.RuneCountInString(items.String()) > 6000 {
		return dispatchReply{}, errors.Join(errUnconfirmedRun, errReceiptSize)
	}
	if len(r.Replies) == 0 {
		r.Replies = nil
	}
	return dispatchReply{Outcome: r.Outcome, Summary: strings.TrimSpace(body.String()), Items: strings.TrimSpace(items.String()), Replies: r.Replies, DeliveryScope: r.DeliveryScope, structured: &r}, nil
}

// Validate only the shape of effective scope IDs here. The transaction still
// checks actual same-board membership/visibility and archival state.
func validateReceiptScopeIDs(scope *kanban.DeliveryScope, card *kanban.CardDetail) error {
	if scope == nil {
		return nil
	}
	links := [][]int64{scope.FollowUpOf, scope.RegressionOf, scope.Verifies}
	if old := card.DeliveryScope; old != nil {
		prior := [][]int64{old.FollowUpOf, old.RegressionOf, old.Verifies}
		for i := range links {
			if links[i] == nil {
				links[i] = prior[i]
			}
		}
	}
	seen := map[int64]bool{}
	for _, ids := range links {
		for _, id := range ids {
			if id <= 0 || id == card.ID || seen[id] {
				return structuredFormat("delivery_scope links must be distinct positive task IDs, not the task itself")
			}
			seen[id] = true
		}
	}
	if len(seen) > 20 {
		return structuredFormat("delivery_scope links may contain at most 20 task IDs")
	}
	return nil
}

func validateStructuredAgainstCard(reply dispatchReply, expected *kanban.CardDetail, review bool) error {
	if reply.structured == nil {
		return structuredFormat("submit_result or the final role-specific JSON object is required")
	}
	r := reply.structured
	if err := kanban.ValidateTestReceiptLines(reply.Summary, expected.Comments...); err != nil {
		return newFormatError(err)
	}
	if !review && (reply.Outcome == outcomeReady || reply.Outcome == outcomeReported) {
		if err := validateReceiptScopeIDs(r.DeliveryScope, expected); err != nil {
			return err
		}
		if err := kanban.ValidateDevelopmentReworkReplies(expected.Comments, reply.Summary, r.Replies); err != nil {
			return newFormatError(err)
		}
		decisions := r.Decisions
		if decisions == nil {
			decisions = []kanban.DecisionReply{}
		}
		if err := kanban.ValidateDecisionReplies(expected.Comments, decisions); err != nil {
			return newFormatError(err)
		}
		if (expected.EvidenceType == "backend" || expected.EvidenceType == "cli" || expected.EvidenceType == "config" || expected.EvidenceType == "docs" || expected.EvidenceType == "mixed") && (strings.TrimSpace(r.Evidence) == "" || strings.EqualFold(strings.TrimSpace(r.Evidence), "N/A") || strings.TrimSpace(r.Evidence) == "不适用" || strings.TrimSpace(r.Evidence) == "未提供") {
			return structuredFormat("evidence must contain actual observed validation, or report a real blocker")
		}
	}
	if review && reply.Outcome == "passed" && strings.TrimSpace(r.Evidence) == "" {
		return structuredFormat("passed requires actual independent verification evidence")
	}
	return nil
}

func structuredReceiptPrompt(review bool) string {
	role := "Completed development needs checked task_items, actual replies to all pending rework/decisions, and delivery_scope. Full has no deferred checks; limited/integration identify unverified checks and owners. Only allowed independent runtime UI evidence may be deferred."
	if review {
		role = "Failed needs distinct actual blockers with IDs, reproduction, expected/actual, fix and retest. Passed needs independent evidence and regression declarations for changed code. Waiting/blocked explain the external blocker in summary/evidence, never blockers. Continue is for remaining independently actionable checks."
	}
	return "Submit the final result using scoped submit_result (stages only; no card movement), or return the same role-specific JSON object if unavailable. Follow exactly one nested result branch. Host supplies version and inapplicable fields. Correct specific field errors in this session without repeating work. Human text has no machine labels, checkboxes or local image links. Use actual staged screenshot filenames/captions, actual test checkpoints (full Git SHA; single-token labels (start alphanumeric, then letters, digits, . _ -, max 48); Unix seconds; exit string; use a distinct run ID for each real execution, including role when needed). Never invent evidence or change an actual failure to passing. " + role + "\nJSON schema: " + string(structuredReceiptSchema(review))
}

func resultAlreadySubmitted(s dispatchSession) bool {
	if s.resultTool == nil {
		return false
	}
	_, ok := s.resultTool.Accepted()
	return ok
}
