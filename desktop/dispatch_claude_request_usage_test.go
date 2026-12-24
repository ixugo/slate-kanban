package desktop

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

const testUsageSession = "abcdefab-1234-4321-8765-abcdefabcdef"

func setupClaudeUsageCursor(t *testing.T, history string) (string, *claudeUsageCursor) {
	t.Helper()
	config, cwd := t.TempDir(), t.TempDir()
	canonical, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(config, "projects", claudeUsageProject(canonical), testUsageSession+".jsonl")
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if history != "" {
		if err := os.WriteFile(path, []byte(history), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cursor := beginClaudeUsageCursor(cwd, config, testUsageSession)
	if cursor == nil {
		t.Fatal("missing cursor")
	}
	return path, cursor
}

func appendClaudeUsage(t *testing.T, path, data string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	if _, err := file.WriteString(data); err != nil {
		t.Fatal(err)
	}
}

func claudeRequestJSON(id, session string) string {
	return fmt.Sprintf(`{"type":"api-request","id":%q,"sessionId":%q,"timestamp":%q,"params":{"model":"actual-model","messages":[{"content":"test synthetic private content"}]}}`, id, session, time.Now().UTC().Format(time.RFC3339Nano)) + "\n"
}

func claudeCostJSON(session string, input int64) string {
	return fmt.Sprintf(`{"type":"cost-state","sessionId":%q,"modelUsage":{"actual-model":{"inputTokens":%d,"outputTokens":8,"cacheReadInputTokens":90,"cacheCreationInputTokens":0}}}`, session, input) + "\n"
}

func finalClaudeUsage() kanban.TokenUsage {
	return kanban.TokenUsage{Source: "claude.result_top_level", InputTokens: new(int64(100)), UncachedInputTokens: new(int64(10)), OutputTokens: new(int64(8)), CacheReadTokens: new(int64(90)), CacheWriteTokens: new(int64(0))}
}

func TestClaudeUsageTranscriptExactInvocation(t *testing.T) {
	history := claudeRequestJSON("old", testUsageSession) + claudeCostJSON(testUsageSession, 11)
	for _, history := range []string{"", history} {
		path, cursor := setupClaudeUsageCursor(t, history)
		appendClaudeUsage(t, path, claudeRequestJSON("new-1", testUsageSession)+claudeRequestJSON("new-1", testUsageSession)+claudeRequestJSON("new-2", testUsageSession)+claudeCostJSON(testUsageSession, 10))
		got := cursor.complete(finalClaudeUsage(), testUsageSession)
		usageWant(t, got.ModelRequests, 2)
		if got.ActualModel != "actual-model" {
			t.Fatalf("actual model=%q", got.ActualModel)
		}
	}
}

func TestClaudeUsageTranscriptUnknownIfCannotReconcile(t *testing.T) {
	for _, tc := range []struct{ name, segment, bound string }{
		{"mismatched final", claudeRequestJSON("one", testUsageSession) + claudeCostJSON(testUsageSession, 11), testUsageSession},
		{"missing final cost", claudeRequestJSON("one", testUsageSession), testUsageSession},
		{"extra request after cost", claudeRequestJSON("one", testUsageSession) + claudeCostJSON(testUsageSession, 10) + claudeRequestJSON("unaccounted", testUsageSession), testUsageSession},
		{"other session", claudeRequestJSON("one", "other") + claudeCostJSON(testUsageSession, 10), testUsageSession},
		{"wrong native result binding", claudeRequestJSON("one", testUsageSession) + claudeCostJSON(testUsageSession, 10), "wrong"},
		{"two final cost reports", claudeRequestJSON("one", testUsageSession) + claudeCostJSON(testUsageSession, 10) + claudeCostJSON(testUsageSession, 10), testUsageSession},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, cursor := setupClaudeUsageCursor(t, "")
			appendClaudeUsage(t, path, tc.segment)
			usage := finalClaudeUsage()
			usage.ActualModel = "observed-response-model"
			got := cursor.complete(usage, tc.bound)
			if got.ModelRequests != nil || got.ActualModel == "" {
				t.Fatalf("must not guess count or discard independent actual model: %+v", got)
			}
		})
	}
}

func TestClaudeUsageTranscriptReplacedAndBounded(t *testing.T) {
	path, cursor := setupClaudeUsageCursor(t, claudeRequestJSON("historical", testUsageSession))
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	appendClaudeUsage(t, path, claudeRequestJSON("current", testUsageSession)+claudeCostJSON(testUsageSession, 10))
	if got := cursor.complete(finalClaudeUsage(), testUsageSession); got.ModelRequests != nil {
		t.Fatal("replaced transcript was counted")
	}
	path, cursor = setupClaudeUsageCursor(t, "")
	appendClaudeUsage(t, path, strings.Repeat(" ", claudeUsageTranscriptLineLimit+1)+"\n"+claudeRequestJSON("current", testUsageSession)+claudeCostJSON(testUsageSession, 10))
	if got := cursor.complete(finalClaudeUsage(), testUsageSession); got.ModelRequests != nil {
		t.Fatal("truncated transcript was counted")
	}
}

func TestClaudeActualObservedModelIndependentOfSnapshots(t *testing.T) {
	c := newDispatchUsageCollector("claude", nil)
	usageFeed(t, c,
		`{"type":"assistant","message":{"id":"m1","model":"actual-model","usage":{"input_tokens":8,"cache_read_input_tokens":90,"cache_creation_input_tokens":0}}}`,
		`{"type":"result","num_turns":95,"usage":{"input_tokens":10,"output_tokens":8,"cache_read_input_tokens":90,"cache_creation_input_tokens":0}}`,
	)
	got := c.Finish()
	if got.ActualModel != "actual-model" || got.ModelRequests != nil {
		t.Fatalf("observed model and reliable requests must remain separate: %+v", got)
	}
}

func TestClaudeUsageTranscriptRejectsReplayedHistoricalEventInAppend(t *testing.T) {
	path, cursor := setupClaudeUsageCursor(t, "")
	old := fmt.Sprintf(`{"type":"api-request","id":"replayed","sessionId":%q,"timestamp":%q}`, testUsageSession, cursor.startedAt.Add(-time.Hour).Format(time.RFC3339Nano)) + "\n"
	appendClaudeUsage(t, path, old+claudeRequestJSON("new", testUsageSession)+claudeCostJSON(testUsageSession, 10))
	got := cursor.complete(finalClaudeUsage(), testUsageSession)
	if got.ModelRequests != nil || got.ActualModel != "actual-model" {
		t.Fatalf("replayed old request must not be counted, but final model remains known: %+v", got)
	}
}
