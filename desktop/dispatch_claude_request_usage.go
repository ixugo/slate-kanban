package desktop

import (
	"bufio"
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
	cursor := &claudeUsageCursor{path: path, session: session, startedAt: time.Now().UTC().Truncate(time.Millisecond)}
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
	}
	return cursor
}

type claudeCostModel struct {
	Input  *int64 `json:"inputTokens"`
	Output *int64 `json:"outputTokens"`
	Read   *int64 `json:"cacheReadInputTokens"`
	Write  *int64 `json:"cacheCreationInputTokens"`
}

type claudeUsageEvent struct {
	Type       string                     `json:"type"`
	Session    string                     `json:"sessionId"`
	ID         string                     `json:"id"`
	Timestamp  string                     `json:"timestamp"`
	ModelUsage map[string]claudeCostModel `json:"modelUsage"`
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

// Only the appended segment from one successful session binding may be
// accounted for. Read metadata fields into a bounded struct, discard all
// message contents/unknown fields, and never retain/log the transcript.
func (c *claudeUsageCursor) complete(usage kanban.TokenUsage, boundSession string) kanban.TokenUsage {
	if c == nil || boundSession != c.session || usage.Source != "claude.result_top_level" {
		return usage
	}
	info, err := os.Lstat(c.path)
	if err != nil || !info.Mode().IsRegular() || c.before != nil && !os.SameFile(c.before, info) ||
		info.Size() <= c.offset || info.Size()-c.offset > claudeUsageTranscriptLimit {
		return usage
	}
	file, err := os.Open(c.path)
	if err != nil {
		return usage
	}
	defer file.Close()
	opened, err := file.Stat()
	if err != nil || !os.SameFile(info, opened) || opened.Size() != info.Size() {
		return usage
	}
	scanner := bufio.NewScanner(io.NewSectionReader(file, c.offset, info.Size()-c.offset))
	scanner.Buffer(make([]byte, 64<<10), claudeUsageTranscriptLineLimit)
	ids := make(map[string]struct{})
	var models map[string]claudeCostModel
	costStates := 0
	countValid := true
	for scanner.Scan() {
		var event claudeUsageEvent
		if json.Unmarshal(scanner.Bytes(), &event) != nil {
			return usage
		}
		switch event.Type {
		case "api-request":
			// Timestamp is only an additional guard against an old event
			// replayed into this append range; the exact cursor remains
			// the binding. Missing or earlier timestamps are not guessed.
			stamp, stampErr := time.Parse(time.RFC3339Nano, event.Timestamp)
			if event.Session != c.session || event.ID == "" || len(event.ID) > 256 || len(ids) >= usageIdentityLimit || costStates > 0 ||
				(!c.startedAt.IsZero() && (stampErr != nil || stamp.Before(c.startedAt))) {
				countValid = false
				continue
			}
			ids[event.ID] = struct{}{}
		case "cost-state":
			if event.Session != c.session {
				return usage
			}
			costStates++
			models = event.ModelUsage
		}
	}
	if scanner.Err() != nil || costStates != 1 {
		return usage
	}
	// The final cost-state must reconcile with the authoritative CLI result.
	// A cumulative resumed history or a different invocation remains unknown.
	if model, ok := costModelMatchesUsage(models, usage); ok {
		usage.ActualModel = model
		if countValid && len(ids) > 0 {
			usage.ModelRequests = new(int64(len(ids)))
		}
	}
	return usage
}
