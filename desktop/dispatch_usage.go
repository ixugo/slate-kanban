package desktop

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"reflect"
	"slices"
	"strings"
	"sync"

	"slate-kanban/internal/core/kanban"
)

// Every collector owns one native CLI invocation, never a whole resumed
// conversation. Provider cache/think counters are subsets, not extra tokens.
// Tool counts are observed calls; tool tokens cannot be inferred from text.
type dispatchUsage = kanban.TokenUsage

const (
	usageLineLimit     = 1 << 20
	usageIdentityLimit = 16384
	usageTokenLimit    = 1_000_000_000_000
)

type usageJSONObject map[string]json.RawMessage

func usageObject(raw json.RawMessage) usageJSONObject {
	var obj usageJSONObject
	if json.Unmarshal(raw, &obj) != nil {
		return nil
	}
	return obj
}

func (o usageJSONObject) str(key string) string {
	var value string
	_ = json.Unmarshal(o[key], &value)
	return value
}

func (o usageJSONObject) obj(key string) usageJSONObject { return usageObject(o[key]) }

func (o usageJSONObject) num(key string) *int64 {
	if len(o[key]) == 0 || bytes.Equal(bytes.TrimSpace(o[key]), []byte("null")) {
		return nil
	}
	var n int64
	if json.Unmarshal(o[key], &n) != nil || n < 0 || n > usageTokenLimit {
		return nil
	}
	return &n
}

func (o usageJSONObject) array(key string) []json.RawMessage {
	var v []json.RawMessage
	_ = json.Unmarshal(o[key], &v)
	return v
}

func usageAdd(values ...*int64) *int64 {
	var sum int64
	for _, v := range values {
		if v == nil {
			return nil
		}
		sum += *v
	}
	return &sum
}

func usageHasTokens(v dispatchUsage) bool {
	return v.InputTokens != nil || v.UncachedInputTokens != nil || v.OutputTokens != nil || v.CacheReadTokens != nil || v.CacheWriteTokens != nil || v.ReasoningTokens != nil
}

func sumUsage(a, b dispatchUsage) dispatchUsage {
	return dispatchUsage{
		InputTokens:         usageAdd(a.InputTokens, b.InputTokens),
		UncachedInputTokens: usageAdd(a.UncachedInputTokens, b.UncachedInputTokens),
		OutputTokens:        usageAdd(a.OutputTokens, b.OutputTokens),
		CacheReadTokens:     usageAdd(a.CacheReadTokens, b.CacheReadTokens),
		CacheWriteTokens:    usageAdd(a.CacheWriteTokens, b.CacheWriteTokens),
		ReasoningTokens:     usageAdd(a.ReasoningTokens, b.ReasoningTokens),
	}
}

// Codex's input and output include cache reads/writes and reasoning respectively.
// OpenAI codex-rs/exec/src/exec_events.rs and core/src/tasks/mod.rs define
// turn.completed.usage as the per-turn counters, not the resumed session total.
func codexReportedUsage(o usageJSONObject) dispatchUsage {
	return dispatchUsage{
		InputTokens:      o.num("input_tokens"),
		OutputTokens:     o.num("output_tokens"),
		CacheReadTokens:  o.num("cached_input_tokens"),
		CacheWriteTokens: o.num("cache_write_input_tokens"),
		ReasoningTokens:  o.num("reasoning_output_tokens"),
	}
}

func separateInputUsage(input, output, read, write, reasoning, total *int64) dispatchUsage {
	// Anthropic/Pi report uncached input separately from cache read/write.
	// If a field is absent, don't manufacture zero; a documented total can
	// recover the exact full input when its output is independently known.
	fullInput := usageAdd(input, read, write)
	if fullInput == nil && total != nil && output != nil && *total >= *output {
		n := *total - *output
		fullInput = &n
	}
	return dispatchUsage{InputTokens: fullInput, UncachedInputTokens: input, OutputTokens: output, CacheReadTokens: read, CacheWriteTokens: write, ReasoningTokens: reasoning}
}

func claudeReportedUsage(o usageJSONObject, result bool) dispatchUsage {
	v := separateInputUsage(o.num("input_tokens"), o.num("output_tokens"), o.num("cache_read_input_tokens"), o.num("cache_creation_input_tokens"), o.obj("output_tokens_details").num("thinking_tokens"), nil)
	if !result {
		// Assistant message_start output_tokens is only a placeholder. Actual
		// output is reported by the result envelope, not by the assistant.
		v.OutputTokens, v.ReasoningTokens = nil, nil
	}
	return v
}

func piReportedUsage(o usageJSONObject) dispatchUsage {
	return separateInputUsage(o.num("input"), o.num("output"), o.num("cacheRead"), o.num("cacheWrite"), nil, o.num("totalTokens"))
}

type usageBatch struct {
	value dispatchUsage
	count int
}

func (b *usageBatch) add(value dispatchUsage) {
	if b.count == 0 {
		b.value = value
	} else {
		b.value = sumUsage(b.value, value)
	}
	b.count++
}

type dispatchUsageCollector struct {
	mu       sync.Mutex
	host     string
	mcpTools map[string]struct{}
	onUpdate func(dispatchUsage)
	pending  []byte
	discard  bool
	finished bool

	// One exec prompt yields one turn.completed; the newest snapshot replaces
	// the previous one rather than adding cumulative/duplicate events.
	codex                 *dispatchUsage
	claudeResult          *dispatchUsage
	claudeMessages        map[[32]byte]dispatchUsage
	claudeOverflow        bool
	claudeModels          map[[32]byte]string
	claudeModelIncomplete bool

	// Pi can run multiple low-level loops (e.g. after compaction). agent_end
	// contains that loop's messages. It replaces provisional message_end
	// counts for that loop and is not added a second time.
	piPast    usageBatch
	piCurrent usageBatch
	piSeen    map[[32]byte]struct{}
	piFinal   bool
	piPartial bool

	toolSeen                        map[[32]byte]usageToolObservation
	toolInputBytes, toolOutputBytes int64
	toolInputKnown, toolOutputKnown int
	toolsObserved                   bool
	mcp, command, other             int64
	toolOverflow                    bool
	last                            dispatchUsage
}

func newDispatchUsageCollector(host string, onUpdate func(dispatchUsage), mcpTools ...string) *dispatchUsageCollector {
	c := &dispatchUsageCollector{host: host, onUpdate: onUpdate, last: dispatchUsage{Source: "unknown"}}
	if len(mcpTools) > 0 {
		c.mcpTools = make(map[string]struct{}, len(mcpTools))
		for _, name := range mcpTools {
			c.mcpTools[strings.ToLower(name)] = struct{}{}
		}
	}
	return c
}

func (c *dispatchUsageCollector) Write(p []byte) (int, error) {
	n := len(p)
	c.mu.Lock()
	if c.finished {
		c.mu.Unlock()
		return n, nil
	}
	for len(p) > 0 {
		line, rest, found := bytes.Cut(p, []byte{'\n'})
		if !c.discard && len(c.pending)+len(line) <= usageLineLimit {
			c.pending = append(c.pending, line...)
		} else {
			c.pending = nil
			c.discard = true
		}
		if !found {
			break
		}
		c.flushLocked()
		p = rest
	}
	value, changed := c.changedLocked()
	c.mu.Unlock()
	if changed && c.onUpdate != nil {
		c.onUpdate(value)
	}
	// Telemetry must never make the native CLI's output write fail.
	return n, nil
}

func (c *dispatchUsageCollector) Finish() dispatchUsage {
	c.mu.Lock()
	if !c.finished {
		c.flushLocked()
		c.finished = true
	}
	value, changed := c.changedLocked()
	c.mu.Unlock()
	if changed && c.onUpdate != nil {
		c.onUpdate(value)
	}
	return value
}

func (c *dispatchUsageCollector) Snapshot() dispatchUsage {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snapshotLocked()
}

func (c *dispatchUsageCollector) changedLocked() (dispatchUsage, bool) {
	value := c.snapshotLocked()
	changed := !reflect.DeepEqual(c.last, value)
	c.last = value
	return value, changed
}

func (c *dispatchUsageCollector) flushLocked() {
	if c.discard {
		c.discard = false
		c.piPartial = true
		c.claudeModelIncomplete = true
		c.toolOverflow = true // a skipped line may contain an unobserved tool
		c.pending = nil
		return
	}
	line := bytes.TrimSpace(c.pending)
	c.pending = c.pending[:0]
	if len(line) == 0 {
		return
	}
	event := usageObject(line)
	if event == nil {
		if c.host == "claude" {
			c.claudeModelIncomplete = true
		}
		return
	}
	switch c.host {
	case "codex":
		c.codexEvent(event)
	case "claude":
		c.claudeEvent(event)
	case "pi", "on-my-pi":
		c.piEvent(event)
	}
}

func (c *dispatchUsageCollector) codexEvent(e usageJSONObject) {
	kind := e.str("type")
	switch kind {
	case "turn.started", "turn.completed", "turn.failed", "item.started", "item.completed", "item.updated":
		c.toolsObserved = true
	}
	if kind == "turn.completed" {
		value := codexReportedUsage(e.obj("usage"))
		if usageHasTokens(value) {
			c.codex = &value
		}
	}
	if kind != "item.started" && kind != "item.completed" && kind != "item.updated" {
		return
	}
	item := e.obj("item")
	switch item.str("type") {
	case "command_execution":
		c.tool(item.str("id"), "command", item["command"], item["aggregated_output"])
	case "mcp_tool_call":
		c.tool(item.str("id"), "mcp", item["arguments"], item["result"])
	case "file_change":
		// Changes are metadata, not the original apply_patch input/output.
		c.tool(item.str("id"), "other", nil, nil)
	case "tool_call":
		// Codex generic calls expose a tool name, never the raw payload.
		c.tool(item.str("id"), classifyUsageTool(item.str("tool")), nil, nil)
	case "web_search", "dynamic_tool_call", "collab_tool_call":
		c.tool(item.str("id"), "other", item["arguments"], item["result"])
	}
}

func (c *dispatchUsageCollector) claudeEvent(e usageJSONObject) {
	switch e.str("type") {
	case "result":
		c.toolsObserved = true
		// The CLI may emit an extra background result. A no-turn notification
		// cannot replace a genuine completed result.
		if turns := e.num("num_turns"); turns != nil && *turns == 0 && c.claudeResult != nil {
			return
		}
		value := claudeReportedUsage(e.obj("usage"), true)
		if usageHasTokens(value) {
			c.claudeResult = &value
		}
	case "assistant":
		c.toolsObserved = true
		msg := e.obj("message")
		for _, raw := range msg.array("content") {
			block := usageObject(raw)
			if block.str("type") == "tool_use" {
				c.tool(block.str("id"), classifyUsageTool(block.str("name")), block["input"], nil)
			}
		}
		// The result usage is top-level only. Do not mix in child agent
		// snapshots or count cumulative modelUsage from resumed sessions.
		if e.str("parent_tool_use_id") != "" {
			return
		}
		id := msg.str("id")
		value := claudeReportedUsage(msg.obj("usage"), false)
		if !usageHasTokens(value) {
			return
		}
		if id == "" {
			c.claudeModelIncomplete = true
			return
		}
		if c.claudeMessages == nil {
			c.claudeMessages = make(map[[32]byte]dispatchUsage)
		}
		key := sha256.Sum256([]byte(id))
		if _, exists := c.claudeMessages[key]; !exists && len(c.claudeMessages) >= usageIdentityLimit {
			c.claudeOverflow = true
			return
		}
		c.claudeMessages[key] = value
		if c.claudeModels == nil {
			c.claudeModels = make(map[[32]byte]string)
		}
		if model := msg.str("model"); validUsageModel(model) {
			if previous := c.claudeModels[key]; previous != "" && previous != model {
				c.claudeModelIncomplete = true
			}
			c.claudeModels[key] = model
		}
	case "user":
		// A result may also appear in a resumed conversation. Only update
		// IDs whose actual invocation was observed in this collector.
		for _, raw := range e.obj("message").array("content") {
			block := usageObject(raw)
			if block.str("type") == "tool_result" {
				c.tool(block.str("tool_use_id"), "", nil, block["content"])
			}
		}
	}
}

func (c *dispatchUsageCollector) piEvent(e usageJSONObject) {
	switch e.str("type") {
	case "agent_start":
		c.toolsObserved = true
		if c.piCurrent.count > 0 {
			if !c.piFinal {
				// A new loop began without an authoritative end for the
				// preceding observed loop. Do not promote its provisional
				// counts into the final provider totals.
				c.piPartial = true
			}
			c.piPast.add(c.piCurrent.value)
		}
		c.piCurrent = usageBatch{}
		c.piSeen = nil
		c.piFinal = false
	case "message_end":
		c.toolsObserved = true
		raw := e["message"]
		msg := usageObject(raw)
		if c.piFinal || msg.str("role") != "assistant" {
			return
		}
		if c.piSeen == nil {
			c.piSeen = make(map[[32]byte]struct{})
		}
		key := sha256.Sum256(raw)
		if id := msg.str("id"); id != "" {
			key = sha256.Sum256([]byte(id))
		}
		if _, exists := c.piSeen[key]; exists {
			return
		}
		if len(c.piSeen) >= usageIdentityLimit {
			c.piPartial = true
			return
		}
		c.piSeen[key] = struct{}{}
		c.piCurrent.add(piReportedUsage(msg.obj("usage")))
	case "agent_end":
		c.toolsObserved = true
		messages := e.array("messages")
		if messages == nil {
			return
		}
		var batch usageBatch
		for _, raw := range messages {
			msg := usageObject(raw)
			if msg.str("role") == "assistant" {
				batch.add(piReportedUsage(msg.obj("usage")))
			}
		}
		// A complete run list is authoritative. A truncated/old host event
		// without assistant messages cannot replace already observed usage.
		if batch.count >= c.piCurrent.count && batch.count > 0 {
			c.piCurrent = batch
			c.piFinal = true
		}
	case "tool_execution_start", "tool_execution_update", "tool_execution_end":
		c.toolsObserved = true
		name := e.str("toolName")
		kind := ""
		if name != "" {
			kind = c.classifyPiTool(name)
		}
		result := e["result"]
		if e.str("type") == "tool_execution_update" {
			result = e["partialResult"]
		}
		c.tool(e.str("toolCallId"), kind, e["args"], result)
	}
}

func (c *dispatchUsageCollector) classifyPiTool(name string) string {
	if _, ok := c.mcpTools[strings.ToLower(name)]; ok {
		return "mcp"
	}
	return classifyUsageTool(name)
}

func classifyUsageTool(name string) string {
	name = strings.ToLower(name)
	if strings.HasPrefix(name, "mcp__") || strings.HasPrefix(name, "mcp:") || strings.HasPrefix(name, "mcp.") {
		return "mcp"
	}
	switch name {
	case "bash", "exec_command", "shell", "run_command", "terminal", "command_execution":
		return "command"
	default:
		return "other"
	}
}

type usageToolObservation struct {
	input, output *int64
}

// Size of a provider-observed decoded string (UTF-8 bytes) or JSON-serialized
// value as emitted by the CLI, not the model's actual token usage, wire size,
// or unique content. A null/omitted field is unknown; empty string is zero.
func usageSerializedBytes(raw json.RawMessage) *int64 {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil
	}
	n := int64(len(raw))
	if raw[0] == '"' {
		var text string
		if json.Unmarshal(raw, &text) != nil {
			return nil
		}
		n = int64(len(text))
	}
	return &n
}

func observeToolBytes(previous **int64, current *int64, total *int64, known *int) {
	if current == nil {
		return
	}
	if *previous == nil {
		*known++
		*total += *current
		*previous = current
	} else if *current > **previous {
		*total += *current - **previous
		*previous = current
	}
}

func (c *dispatchUsageCollector) tool(id, kind string, input, output json.RawMessage) {
	// Native protocol IDs correlate start/update/finish. Only numeric maxima
	// are retained; arguments, commands and results are never persisted.
	if id == "" {
		return
	}
	if c.toolSeen == nil {
		c.toolSeen = make(map[[32]byte]usageToolObservation)
	}
	key := sha256.Sum256([]byte(id))
	call, exists := c.toolSeen[key]
	if !exists {
		if kind == "" {
			return
		}
		if len(c.toolSeen) >= usageIdentityLimit {
			c.toolOverflow = true
			return
		}
		switch kind {
		case "mcp":
			c.mcp++
		case "command":
			c.command++
		default:
			c.other++
		}
	}
	observeToolBytes(&call.input, usageSerializedBytes(input), &c.toolInputBytes, &c.toolInputKnown)
	observeToolBytes(&call.output, usageSerializedBytes(output), &c.toolOutputBytes, &c.toolOutputKnown)
	c.toolSeen[key] = call
}

func (c *dispatchUsageCollector) snapshotLocked() dispatchUsage {
	value := dispatchUsage{Source: "unknown"}
	switch c.host {
	case "codex":
		if c.codex != nil {
			value = *c.codex
			value.Source = "codex.turn_completed"
		}
	case "claude":
		if c.claudeResult != nil {
			value = *c.claudeResult
			value.Source = "claude.result_top_level"
			// Observed response model names are independent of snapshot token
			// reconciliation. No request count is inferred from message IDs.
			if !c.claudeOverflow && !c.claudeModelIncomplete && len(c.claudeModels) > 0 && len(c.claudeModels) == len(c.claudeMessages) {
				models := make([]string, 0, len(c.claudeModels))
				for _, model := range c.claudeModels {
					models = append(models, model)
				}
				slices.Sort(models)
				if model := strings.Join(slices.Compact(models), ", "); len(model) <= 256 {
					value.ActualModel = model
				}
			}
		} else if len(c.claudeMessages) > 0 {
			var batch usageBatch
			for _, msg := range c.claudeMessages {
				batch.add(msg)
			}
			value = batch.value
			value.Source = "claude.assistant_observed"
			if c.claudeOverflow {
				value.Source = "claude.assistant_partial"
			}
		}
	case "pi", "on-my-pi":
		batch := c.piPast
		if c.piCurrent.count > 0 {
			batch.add(c.piCurrent.value)
		}
		if batch.count > 0 {
			value = batch.value
			value.Source = "pi.message_end_observed"
			if c.piFinal {
				value.Source = "pi.agent_end"
			}
			if c.piPartial {
				value.Source = "pi.partial_observed"
			}
		}
	}
	if c.toolsObserved {
		mcp, command, other := c.mcp, c.command, c.other
		total := mcp + command + other
		value.ToolCalls, value.MCPCalls, value.CommandCalls, value.OtherToolCalls = &total, &mcp, &command, &other
		// A reported size represents all observed calls, not a hidden
		// subtotal. Keep unknown if any call lacks its corresponding field.
		if c.toolInputKnown == len(c.toolSeen) {
			n := c.toolInputBytes
			value.ToolInputBytes = &n
		}
		if c.toolOutputKnown == len(c.toolSeen) {
			n := c.toolOutputBytes
			value.ToolOutputBytes = &n
		}
		if c.toolOverflow {
			// The cap prevents unbounded identities in a malformed run. The
			// already observed counts are not safe exact totals thereafter.
			value.ToolCalls, value.MCPCalls, value.CommandCalls, value.OtherToolCalls = nil, nil, nil, nil
			value.ToolInputBytes, value.ToolOutputBytes = nil, nil
		}
	}
	return value
}
