package desktop

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json/v2"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"slate-kanban/internal/core/kanban"
)

// Only a native thread.started binding and an exact read-only indexed rollout
// are trusted. The local ledger never reads credentials or other conversations.
type codexUsageCursor struct {
	config, cwd, prior, path string
	before                   os.FileInfo
	offset                   int64
	startedAt                time.Time
	baseline                 *codexUsageRecord
	priorResponses           map[string]bool
}

func codexUsageConfig(env []string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], "CODEX_HOME="); ok && value != "" {
			if filepath.IsAbs(value) {
				return value
			}
			return ""
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".codex")
}

// Query only the exact ID; an absent or unknown Codex state schema is not
// permission to guess based on filenames, recent history or timestamps.
func codexUsageRollout(config, id string) string {
	if !filepath.IsAbs(config) || !claudeUsageSessionID.MatchString(id) {
		return ""
	}
	state := codexStatePath(config)
	if state == "" {
		return ""
	}
	dsn := "file:" + (&url.URL{Path: filepath.ToSlash(state)}).EscapedPath() + "?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(100)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return ""
	}
	defer db.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()
	var path string
	if err := db.QueryRowContext(ctx, "SELECT rollout_path FROM threads WHERE id=?", id).Scan(&path); err != nil {
		return ""
	}
	if !filepath.IsAbs(path) || !strings.HasSuffix(filepath.Base(path), "-"+id+".jsonl") || !strings.HasPrefix(filepath.Base(path), "rollout-") {
		return ""
	}
	sessions, err := filepath.EvalSymlinks(filepath.Join(config, "sessions"))
	if err != nil {
		return ""
	}
	actual, err := filepath.EvalSymlinks(path)
	if err != nil {
		return ""
	}
	rel, err := filepath.Rel(sessions, actual)
	if err != nil || !filepath.IsLocal(rel) || rel == "." || filepath.Base(actual) != filepath.Base(path) {
		return ""
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() {
		return ""
	}
	return actual
}

func beginCodexUsageCursor(dir, config, prior string) *codexUsageCursor {
	cwd, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(cwd) || !filepath.IsAbs(config) {
		return nil
	}
	c := &codexUsageCursor{config: config, cwd: cwd, prior: prior, startedAt: time.Now().UTC().Truncate(time.Millisecond)}
	if prior == "" {
		return c
	}
	c.path = codexUsageRollout(config, prior)
	file, err := os.Open(c.path)
	if err != nil {
		return nil
	}
	defer file.Close()
	c.before, err = file.Stat()
	if err != nil || !c.before.Mode().IsRegular() || c.before.Size() == 0 {
		return nil
	}
	c.offset = c.before.Size()
	var last [1]byte
	if _, err = file.ReadAt(last[:], c.offset-1); err != nil || last[0] != '\n' {
		return nil
	}
	if !codexUsageHeader(file, cwd, prior, time.Time{}) {
		return nil
	}
	// Only the tail of the exact prior file is used to establish the
	// previous turn and its cumulative checkpoint; never count it again.
	c.priorResponses = map[string]bool{}
	start := max(int64(0), c.offset-claudeUsageTranscriptLineLimit)
	scanner := bufio.NewScanner(io.NewSectionReader(file, start, c.offset-start))
	scanner.Buffer(make([]byte, 64<<10), claudeUsageTranscriptLineLimit)
	if start > 0 {
		scanner.Scan()
	} // potentially partial first record
	for scanner.Scan() {
		event, ok := parseCodexUsageRecord(scanner.Bytes())
		if !ok {
			return nil
		}
		if event != nil {
			if !event.validSession(prior) {
				return nil
			}
			if len(c.priorResponses) >= usageIdentityLimit {
				return nil
			}
			c.priorResponses[event.response] = true
			c.baseline = event
		}
	}
	if scanner.Err() != nil || c.baseline == nil {
		return nil
	}
	return c
}

func codexUsageHeader(file *os.File, cwd, id string, started time.Time) bool {
	scanner := bufio.NewScanner(io.NewSectionReader(file, 0, claudeUsageTranscriptLineLimit))
	scanner.Buffer(make([]byte, 64<<10), claudeUsageTranscriptLineLimit)
	if !scanner.Scan() {
		return false
	}
	var data struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
		Payload   struct {
			ID        string `json:"id"`
			Cwd       string `json:"cwd"`
			Timestamp string `json:"timestamp"`
		} `json:"payload"`
	}
	if json.Unmarshal(scanner.Bytes(), &data) != nil || data.Type != "session_meta" || data.Payload.ID != id {
		return false
	}
	if !filepath.IsAbs(data.Payload.Cwd) {
		return false
	}
	dir, err := filepath.EvalSymlinks(data.Payload.Cwd)
	// The actual invocation cwd was resolved at launch. The host can
	// remove its isolated checkout before telemetry is persisted.
	if os.IsNotExist(err) {
		dir, err = filepath.Clean(data.Payload.Cwd), nil
	}
	if err != nil || dir != cwd {
		return false
	}
	stamp, err := time.Parse(time.RFC3339Nano, data.Payload.Timestamp)
	return err == nil && (started.IsZero() || !stamp.Before(started))
}

type codexUsageNumbers struct {
	Input     *int64 `json:"input_tokens"`
	Read      *int64 `json:"cached_input_tokens"`
	Write     *int64 `json:"cache_write_input_tokens"`
	Output    *int64 `json:"output_tokens"`
	Reasoning *int64 `json:"reasoning_output_tokens"`
	Total     *int64 `json:"total_tokens"`
}

type codexUsageTotals [6]int64

func (n codexUsageNumbers) totals() (codexUsageTotals, bool) {
	var t codexUsageTotals
	for i, v := range []*int64{n.Input, n.Read, n.Write, n.Output, n.Reasoning, n.Total} {
		if v == nil || *v < 0 || *v > usageTokenLimit {
			return t, false
		}
		t[i] = *v
	}
	return t, t[1]+t[2] <= t[0] && t[4] <= t[3] && t[0]+t[3] == t[5]
}

func (a codexUsageTotals) add(b codexUsageTotals) (codexUsageTotals, bool) {
	for i, v := range b {
		if a[i] > usageTokenLimit-v {
			return a, false
		}
		a[i] += v
	}
	return a, true
}

type codexUsageRecord struct {
	session, thread, turn, root, response, model string
	at                                           time.Time
	delta, turnTotal, threadTotal                codexUsageTotals
}

func (r codexUsageRecord) validSession(id string) bool {
	return r.thread == id && r.session == id && claudeUsageSessionID.MatchString(r.turn) && r.turn == r.root &&
		r.response != "" && len(r.response) <= 256 && validUsageModel(r.model)
}

func parseCodexUsageRecord(line []byte) (*codexUsageRecord, bool) {
	var envelope struct {
		Type      string `json:"type"`
		Timestamp string `json:"timestamp"`
	}
	if json.Unmarshal(line, &envelope) != nil {
		return nil, false
	}
	if envelope.Type != "token_usage_record" {
		return nil, true
	}
	var event struct {
		Payload struct {
			Session     string            `json:"session_id"`
			Thread      string            `json:"thread_id"`
			Turn        string            `json:"turn_id"`
			Root        string            `json:"root_turn_id"`
			Response    string            `json:"response_id"`
			Model       string            `json:"model"`
			Delta       codexUsageNumbers `json:"usage"`
			TurnTotal   codexUsageNumbers `json:"turn_token_usage"`
			ThreadTotal codexUsageNumbers `json:"thread_token_usage"`
		} `json:"payload"`
	}
	if json.Unmarshal(line, &event) != nil {
		return nil, false
	}
	p := event.Payload
	delta, ok1 := p.Delta.totals()
	turn, ok2 := p.TurnTotal.totals()
	thread, ok3 := p.ThreadTotal.totals()
	at, err := time.Parse(time.RFC3339Nano, envelope.Timestamp)
	if !ok1 || !ok2 || !ok3 || err != nil {
		return nil, false
	}
	return &codexUsageRecord{p.Session, p.Thread, p.Turn, p.Root, p.Response, p.Model, at, delta, turn, thread}, true
}

func codexUsageThread(events string) string {
	var id string
	for line := range strings.SplitSeq(events, "\n") {
		var event struct {
			Type   string `json:"type"`
			Thread string `json:"thread_id"`
		}
		if json.Unmarshal([]byte(line), &event) != nil || event.Type != "thread.started" {
			continue
		}
		if !claudeUsageSessionID.MatchString(event.Thread) || id != "" && event.Thread != id {
			return ""
		}
		id = event.Thread
	}
	return id
}

func (c *codexUsageCursor) complete(usage kanban.TokenUsage, events string, nativeOnly ...bool) kanban.TokenUsage {
	derive := len(nativeOnly) > 0 && nativeOnly[0]
	if c == nil || (!derive && usage.Source != "codex.turn_completed") {
		return usage
	}
	id := codexUsageThread(events)
	if id == "" || c.prior != "" && id != c.prior {
		return usage
	}
	path := codexUsageRollout(c.config, id)
	if path == "" || c.prior != "" && path != c.path {
		return usage
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || c.before != nil && !os.SameFile(c.before, info) ||
		info.Size() <= c.offset || info.Size()-c.offset > claudeUsageTranscriptLimit {
		return usage
	}
	file, err := os.Open(path)
	if err != nil {
		return usage
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != info.Size() {
		return usage
	}
	since := c.startedAt
	if c.prior != "" {
		since = time.Time{}
	}
	if !codexUsageHeader(file, c.cwd, id, since) {
		return usage
	}
	var last [1]byte
	if _, err := file.ReadAt(last[:], info.Size()-1); err != nil || last[0] != '\n' {
		return usage
	}
	scanner := bufio.NewScanner(io.NewSectionReader(file, c.offset, info.Size()-c.offset))
	scanner.Buffer(make([]byte, 64<<10), claudeUsageTranscriptLineLimit)
	ids := map[string]codexUsageRecord{}
	names := map[string]bool{}
	var total, threadTotal codexUsageTotals
	var turn string
	var reported int64
	if c.baseline != nil {
		threadTotal = c.baseline.threadTotal
	}
	for scanner.Scan() {
		record, ok := parseCodexUsageRecord(scanner.Bytes())
		if !ok {
			return usage
		}
		if record == nil {
			continue
		}
		r := *record
		if !r.validSession(id) || r.at.Before(c.startedAt) || c.priorResponses[r.response] || c.baseline != nil && r.turn == c.baseline.turn ||
			turn != "" && r.turn != turn {
			return usage
		}
		if old, ok := ids[r.response]; ok {
			r.at = old.at // same response may be logged twice at different times
			if old != r {
				return usage
			}
			continue
		}
		if len(ids) >= usageIdentityLimit {
			return usage
		}
		turn = r.turn
		total, ok = total.add(r.delta)
		if !ok || total != r.turnTotal {
			return usage
		}
		expected, ok := threadTotal.add(r.delta)
		// Native thread counters can restart at a fresh invocation; the
		// exact append cursor and independently reconciled turn still bind it.
		if len(ids) == 0 && c.baseline != nil && r.threadTotal == r.delta {
			expected, ok = r.delta, true
		}
		if !ok || expected != r.threadTotal {
			return usage
		}
		threadTotal = r.threadTotal
		ids[r.response] = r
		if r.delta[5] > 0 {
			reported++
			names[r.model] = true
		}
	}
	if scanner.Err() != nil || reported == 0 {
		return usage
	}
	if derive {
		usage.Source = "codex.native_terminal_partial"
		usage.InputTokens = new(total[0])
		usage.CacheReadTokens = new(total[1])
		usage.CacheWriteTokens = new(total[2])
		usage.OutputTokens = new(total[3])
		usage.ReasoningTokens = new(total[4])
	} else {
		for i, n := range []*int64{usage.InputTokens, usage.CacheReadTokens, usage.CacheWriteTokens, usage.OutputTokens, usage.ReasoningTokens} {
			if n == nil || *n != total[i] {
				return usage
			}
		}
	}
	models := make([]string, 0, len(names))
	for n := range names {
		models = append(models, n)
	}
	slices.Sort(models)
	model := strings.Join(models, ", ")
	if len(model) > 256 {
		return usage
	}
	usage.ActualModel = model
	usage.ModelRequests = new(reported)
	if derive {
		ordinary := total[0] - total[1] - total[2]
		usage.UncachedInputTokens = new(ordinary)
		usage.Reconciliation = &kanban.UsageReconciliation{Status: "native_only_partial", NativeObservedRequests: reported, NativeTerminalRequests: reported, NativeAttemptRecords: reported, Native: &kanban.ProviderUsageNumbers{Input: usage.InputTokens, Ordinary: usage.UncachedInputTokens, CacheRead: usage.CacheReadTokens, CacheWrite: usage.CacheWriteTokens, Output: usage.OutputTokens}}
	}
	return usage
}
