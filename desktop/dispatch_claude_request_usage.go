package desktop

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/json/v2"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"

	"slate-kanban/internal/core/kanban"
)

const claudeUsageTranscriptLimit = 64 << 20
const claudeUsageTranscriptLineLimit = 8 << 20

var claudeUsageSessionID = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

// Only the exact CLI cwd/session transcript is considered. No directory scan,
// mtime heuristic, historical messages or credentials are needed.
type claudeUsageCursor struct {
	path, session string
	offset        int64
	before        os.FileInfo
	startedAt     time.Time
	priorIDs      map[[32]byte]struct{}
	priorCost     map[string]claudeCostModel
	priorKnown    bool
}

func claudeUsageProject(dir string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return '-'
	}, dir)
}

func claudeUsageConfig(env []string) string {
	for i := len(env) - 1; i >= 0; i-- {
		if value, ok := strings.CutPrefix(env[i], "CLAUDE_CONFIG_DIR="); ok && value != "" {
			if filepath.IsAbs(value) {
				return value
			}
			return "" // relative/ambiguous configuration is not guessed
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	return filepath.Join(home, ".claude")
}

func beginClaudeUsageCursor(dir, config, session string) *claudeUsageCursor {
	if !filepath.IsAbs(config) || !claudeUsageSessionID.MatchString(session) {
		return nil
	}
	// Claude resolves its project from the actual working directory.
	cwd, err := filepath.EvalSymlinks(dir)
	if err != nil || !filepath.IsAbs(cwd) {
		return nil
	}
	path := filepath.Join(config, "projects", claudeUsageProject(cwd), session+".jsonl")
	cursor := &claudeUsageCursor{path: path, session: session, startedAt: time.Now().UTC().Truncate(time.Millisecond), priorKnown: true, priorIDs: map[[32]byte]struct{}{}}
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return cursor
	}
	if err != nil || !info.Mode().IsRegular() {
		return nil
	}
	cursor.before, cursor.offset = info, info.Size()
	if cursor.offset > 0 {
		file, err := os.Open(path)
		if err != nil {
			return nil
		}
		defer file.Close()
		opened, err := file.Stat()
		var last [1]byte
		if err != nil || !os.SameFile(info, opened) {
			return nil
		}
		if _, err := file.ReadAt(last[:], cursor.offset-1); err != nil || last[0] != '\n' {
			return nil
		}
		cursor.priorKnown = cursor.readPrior(file)
	}
	return cursor
}

type claudeCostModel struct {
	Input  *int64 `json:"inputTokens"`
	Output *int64 `json:"outputTokens"`
	Read   *int64 `json:"cacheReadInputTokens"`
	Write  *int64 `json:"cacheCreationInputTokens"`
}

type claudeNativeNumbers struct {
	Ordinary   *int64 `json:"input_tokens"`
	CacheRead  *int64 `json:"cache_read_input_tokens"`
	CacheWrite *int64 `json:"cache_creation_input_tokens"`
	Output     *int64 `json:"output_tokens"`
}
type claudeUsageEvent struct {
	Type          string                     `json:"type"`
	Session       string                     `json:"sessionId"`
	ID            string                     `json:"id"`
	Timestamp     string                     `json:"timestamp"`
	ModelUsage    map[string]claudeCostModel `json:"modelUsage"`
	RequestRef    string                     `json:"requestRef"`
	UsageID       string                     `json:"usageID"`
	UsageIDLegacy string                     `json:"usage_id"`
	Message       struct {
		StopReason    string              `json:"stop_reason"`
		Model         string              `json:"model"`
		UsageID       string              `json:"usageID"`
		UsageIDLegacy string              `json:"usage_id"`
		Usage         claudeNativeNumbers `json:"usage"`
	} `json:"message"`
}

func validUsageModel(model string) bool {
	if model == "" || len(model) > 256 {
		return false
	}
	for _, r := range model {
		if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("._:/@+-", r)) {
			return false
		}
	}
	return true
}

func costModelMatchesUsage(models map[string]claudeCostModel, usage kanban.TokenUsage) (string, bool) {
	if len(models) == 0 || len(models) > usageIdentityLimit {
		return "", false
	}
	sums := [4]int64{}
	names := make([]string, 0, len(models))
	for name, model := range models {
		if !validUsageModel(name) {
			return "", false
		}
		names = append(names, name)
		for i, n := range []*int64{model.Input, model.Output, model.Read, model.Write} {
			if n == nil || *n < 0 || *n > usageTokenLimit || sums[i] > usageTokenLimit-*n {
				return "", false
			}
			sums[i] += *n
		}
	}
	for i, n := range []*int64{usage.UncachedInputTokens, usage.OutputTokens, usage.CacheReadTokens, usage.CacheWriteTokens} {
		if n == nil || sums[i] != *n {
			return "", false
		}
	}
	slices.Sort(names)
	name := strings.Join(names, ", ")
	return name, len(name) <= 256
}

// readPrior makes cross-attempt replay detection exact for bounded local
// history. Huge/truncated/unsupported ledgers retain the original CLI report
// and unknown native coverage rather than assuming the preceding IDs.
func (c *claudeUsageCursor) readPrior(f *os.File) bool {
	if c.offset > claudeUsageTranscriptLimit {
		return false
	}
	scan := bufio.NewScanner(io.NewSectionReader(f, 0, c.offset))
	scan.Buffer(make([]byte, 64<<10), claudeUsageTranscriptLineLimit)
	for scan.Scan() {
		var e claudeUsageEvent
		if json.Unmarshal(scan.Bytes(), &e) != nil {
			return false
		}
		if e.Session != c.session {
			continue
		}
		if e.Type == "cost-state" {
			c.priorCost = e.ModelUsage
		}
		if e.Type == "api-request" || e.Type == "assistant" {
			for _, id := range []string{e.ID, e.RequestRef, e.UsageID, e.UsageIDLegacy, e.Message.UsageID, e.Message.UsageIDLegacy} {
				if id == "" || len(id) > 256 {
					continue
				}
				c.priorIDs[sha256.Sum256([]byte(id))] = struct{}{}
				if len(c.priorIDs) > usageIdentityLimit {
					return false
				}
			}
		}
	}
	return scan.Err() == nil
}

type nativeUsageValue struct{ ordinary, read, write, output int64 }

func nativeValue(v claudeNativeNumbers) (nativeUsageValue, bool) {
	for _, x := range []*int64{v.Ordinary, v.CacheRead, v.CacheWrite, v.Output} {
		if x == nil || *x < 0 || *x > usageTokenLimit {
			return nativeUsageValue{}, false
		}
	}
	return nativeUsageValue{*v.Ordinary, *v.CacheRead, *v.CacheWrite, *v.Output}, true
}
func (v nativeUsageValue) add(w nativeUsageValue) nativeUsageValue {
	return nativeUsageValue{v.ordinary + w.ordinary, v.read + w.read, v.write + w.write, v.output + w.output}
}
func (v nativeUsageValue) numbers() *kanban.ProviderUsageNumbers {
	return &kanban.ProviderUsageNumbers{Input: new(v.ordinary + v.read + v.write), Ordinary: new(v.ordinary), CacheRead: new(v.read), CacheWrite: new(v.write), Output: new(v.output)}
}
func reportNumbers(u kanban.TokenUsage) *kanban.ProviderUsageNumbers {
	return &kanban.ProviderUsageNumbers{Input: u.InputTokens, Ordinary: u.UncachedInputTokens, CacheRead: u.CacheReadTokens, CacheWrite: u.CacheWriteTokens, Output: u.OutputTokens}
}
func (v nativeUsageValue) equals(u kanban.TokenUsage) bool {
	return u.InputTokens != nil && *u.InputTokens == v.ordinary+v.read+v.write && u.UncachedInputTokens != nil && *u.UncachedInputTokens == v.ordinary && u.CacheReadTokens != nil && *u.CacheReadTokens == v.read && u.CacheWriteTokens != nil && *u.CacheWriteTokens == v.write && u.OutputTokens != nil && *u.OutputTokens == v.output
}
func (v nativeUsageValue) strongerThan(u kanban.TokenUsage) bool {
	in := v.ordinary + v.read + v.write
	if u.InputTokens == nil || u.OutputTokens == nil {
		return true
	}
	return in >= *u.InputTokens && v.output >= *u.OutputTokens && (in > *u.InputTokens || v.output > *u.OutputTokens)
}
func costValues(m map[string]claudeCostModel) (nativeUsageValue, bool) {
	var sum nativeUsageValue
	if len(m) == 0 || len(m) > usageIdentityLimit {
		return sum, false
	}
	for model, c := range m {
		if !validUsageModel(model) {
			return nativeUsageValue{}, false
		}
		v, ok := nativeValue(claudeNativeNumbers{Ordinary: c.Input, CacheRead: c.Read, CacheWrite: c.Write, Output: c.Output})
		if !ok {
			return nativeUsageValue{}, false
		}
		sum = sum.add(v)
	}
	return sum, true
}
func costDifference(current, prior map[string]claudeCostModel) (nativeUsageValue, bool) {
	cur, ok := costValues(current)
	if !ok {
		return nativeUsageValue{}, false
	}
	old, ok := costValues(prior)
	if !ok {
		return nativeUsageValue{}, false
	}
	// Each prior model's cumulative counter must remain monotonic. A reset
	// or disappeared model is unknown, not a manufactured zero/difference.
	for model, b := range prior {
		a, ok := current[model]
		if !ok {
			return nativeUsageValue{}, false
		}
		for i, v := range []*int64{a.Input, a.Read, a.Write, a.Output} {
			p := []*int64{b.Input, b.Read, b.Write, b.Output}[i]
			if v == nil || p == nil || *v < *p {
				return nativeUsageValue{}, false
			}
		}
	}
	return nativeUsageValue{cur.ordinary - old.ordinary, cur.read - old.read, cur.write - old.write, cur.output - old.output}, true
}

type nativeRequestObservation struct {
	seen     bool
	terminal *nativeUsageValue
	model    string
	conflict bool
}

func validNativeRef(id string) bool { return id != "" && len(id) <= 256 }

// Only the exact appended native invocation, never replayed blocks or a
// whole resumed conversation, can contribute confirmed child usage. CLI
// final, native terminal sums and cumulative cost deltas are separate audit
// facts; select one canonical report, never add them.
func (c *claudeUsageCursor) complete(usage kanban.TokenUsage, boundSession string) kanban.TokenUsage {
	if c == nil || boundSession != c.session || !c.priorKnown {
		return usage
	}
	info, err := os.Lstat(c.path)
	if err != nil || !info.Mode().IsRegular() || c.before != nil && !os.SameFile(c.before, info) || info.Size() <= c.offset || info.Size()-c.offset > claudeUsageTranscriptLimit {
		return usage
	}
	f, err := os.Open(c.path)
	if err != nil {
		return usage
	}
	defer f.Close()
	opened, err := f.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != info.Size() {
		return usage
	}
	end := info.Size()
	// A killed CLI may leave a torn last JSON line. Earlier complete terminal
	// records remain valid; the truncated suffix cannot establish coverage.
	var last [1]byte
	if _, err := f.ReadAt(last[:], end-1); err != nil {
		return usage
	}
	if last[0] != '\n' {
		tailSize := min(end-c.offset, int64(claudeUsageTranscriptLineLimit))
		tail := make([]byte, tailSize)
		if _, err := f.ReadAt(tail, end-tailSize); err != nil {
			return usage
		}
		newline := bytes.LastIndexByte(tail, '\n')
		if newline < 0 {
			return usage
		}
		end -= tailSize - int64(newline) - 1
	}

	scanner := bufio.NewScanner(io.NewSectionReader(f, c.offset, end-c.offset))
	scanner.Buffer(make([]byte, 64<<10), claudeUsageTranscriptLineLimit)
	attempts := map[string]*nativeRequestObservation{}
	aliases := map[string]string{}
	var models map[string]claudeCostModel
	costStates := 0
	costTailValid := end == info.Size()
	coverageValid := costTailValid
	for scanner.Scan() {
		var e claudeUsageEvent
		if json.Unmarshal(scanner.Bytes(), &e) != nil {
			return usage
		}
		switch e.Type {
		case "api-request":
			stamp, stampErr := time.Parse(time.RFC3339Nano, e.Timestamp)
			if e.Session != c.session || !validNativeRef(e.ID) || len(attempts) >= usageIdentityLimit || (!c.startedAt.IsZero() && (stampErr != nil || stamp.Before(c.startedAt))) {
				coverageValid = false
				continue
			}
			if _, old := c.priorIDs[sha256.Sum256([]byte(e.ID))]; old {
				coverageValid = false
				continue
			}
			if costStates > 0 {
				costTailValid = false
			}
			if attempts[e.ID] == nil {
				attempts[e.ID] = &nativeRequestObservation{}
			}
			for _, alias := range []string{e.UsageID, e.UsageIDLegacy} {
				if !validNativeRef(alias) {
					continue
				}
				if _, old := c.priorIDs[sha256.Sum256([]byte(alias))]; old {
					coverageValid = false
					continue
				}
				if other := aliases[alias]; other != "" && other != e.ID {
					coverageValid = false
					aliases[alias] = "!ambiguous"
					continue
				}
				aliases[alias] = e.ID
			}
		case "assistant":
			if e.Session != c.session {
				coverageValid = false
				continue
			}
			stamp, stampErr := time.Parse(time.RFC3339Nano, e.Timestamp)
			if !c.startedAt.IsZero() && (stampErr != nil || stamp.Before(c.startedAt)) {
				coverageValid = false
				continue
			}
			ref := e.RequestRef
			if ref == "" {
				for _, id := range []string{e.UsageID, e.UsageIDLegacy, e.Message.UsageID, e.Message.UsageIDLegacy} {
					if validNativeRef(id) {
						ref = id
						break
					}
				}
			}
			if alias := aliases[ref]; alias != "" {
				ref = alias
			}
			obs := attempts[ref]
			if !validNativeRef(ref) || obs == nil {
				coverageValid = false
				continue
			}
			obs.seen = true
			if e.Message.StopReason == "" {
				continue
			} // never treat message_start as final billing
			v, ok := nativeValue(e.Message.Usage)
			if !ok {
				coverageValid = false
				continue
			}
			if obs.terminal != nil && (*obs.terminal != v || obs.model != e.Message.Model) {
				obs.conflict = true
				coverageValid = false
				continue
			}
			obs.terminal = &v
			obs.model = e.Message.Model
		case "cost-state":
			if e.Session != c.session {
				coverageValid = false
				costTailValid = false
				continue
			}
			costStates++
			models = e.ModelUsage
		}
	}
	if scanner.Err() != nil {
		return usage
	}
	finalAvailable := usage.Source == "claude.result_top_level" && usageHasTokens(usage)
	rec := &kanban.UsageReconciliation{Status: "cli_partial_native", NativeAttemptRecords: int64(len(attempts))}
	if finalAvailable {
		rec.CLIFinal = reportNumbers(usage)
	}
	var native nativeUsageValue
	nativeModels := map[string]bool{}
	for _, obs := range attempts {
		if obs.seen {
			rec.NativeObservedRequests++
		}
		if obs.terminal != nil && !obs.conflict {
			rec.NativeTerminalRequests++
			native = native.add(*obs.terminal)
			if validUsageModel(obs.model) {
				nativeModels[obs.model] = true
			}
		}
	}
	rec.NativeComplete = coverageValid && rec.NativeAttemptRecords > 0 && rec.NativeTerminalRequests == rec.NativeAttemptRecords
	if rec.NativeTerminalRequests > 0 {
		rec.Native = native.numbers()
	}
	if cur, ok := costValues(models); ok {
		rec.CostCurrent = cur.numbers()
		if old, ok := costValues(c.priorCost); ok {
			rec.CostPrevious = old.numbers()
		}
		if costStates == 1 && costTailValid {
			if c.offset == 0 {
				rec.CostDelta = cur.numbers()
			} else if delta, ok := costDifference(models, c.priorCost); ok {
				rec.CostDelta = delta.numbers()
			}
		}
		if finalAvailable {
			if model, ok := costModelMatchesUsage(models, usage); ok {
				usage.ActualModel = model
			}
		}
	}
	if rec.NativeTerminalRequests == 0 && rec.NativeAttemptRecords == 0 && rec.CostCurrent == nil {
		return usage
	}
	usage.Reconciliation = rec
	if rec.NativeTerminalRequests == 0 {
		return usage
	}
	costConflict := false
	if rec.CostDelta != nil {
		d := rec.CostDelta
		costConflict = rec.NativeComplete && (*d.Ordinary != native.ordinary || *d.CacheRead != native.read || *d.CacheWrite != native.write || *d.Output != native.output)
	}
	if finalAvailable && native.equals(usage) && rec.NativeComplete {
		rec.Status = "matched"
		if costConflict {
			rec.Status = "conflict"
		}
		usage.ModelRequests = new(rec.NativeTerminalRequests)
		return usage
	}
	chooseNative := !finalAvailable || native.strongerThan(usage)
	if finalAvailable && (rec.NativeComplete && !native.equals(usage) || chooseNative || costConflict) {
		rec.Status = "conflict"
	}
	if !chooseNative {
		return usage
	}
	if !finalAvailable {
		rec.Status = "native_only_partial"
	}
	// Terminal subset is real usage even when the CLI never reports a final
	// envelope. Store it as explicitly partial, not as a full CLI bill.
	num := native.numbers()
	usage.InputTokens, usage.UncachedInputTokens, usage.CacheReadTokens, usage.CacheWriteTokens, usage.OutputTokens = num.Input, num.Ordinary, num.CacheRead, num.CacheWrite, num.Output
	usage.ReasoningTokens = nil
	usage.ModelRequests = new(rec.NativeTerminalRequests)
	usage.Source = "claude.native_terminal_partial"
	if len(nativeModels) > 0 {
		names := make([]string, 0, len(nativeModels))
		for name := range nativeModels {
			names = append(names, name)
		}
		slices.Sort(names)
		if models := strings.Join(names, ", "); len(models) <= 256 {
			usage.ActualModel = models
		}
	}
	return usage
}
