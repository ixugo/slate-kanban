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

func claudeTerminalJSON(ref, session string, ordinary, read, write, output int64) string {
	return fmt.Sprintf(`{"type":"assistant","sessionId":%q,"timestamp":%q,"requestRef":%q,"message":{"model":"actual-model","stop_reason":"end_turn","usage":{"input_tokens":%d,"cache_read_input_tokens":%d,"cache_creation_input_tokens":%d,"output_tokens":%d}}}`, session, time.Now().UTC().Format(time.RFC3339Nano), ref, ordinary, read, write, output) + "\n"
}

func finalClaudeUsage() kanban.TokenUsage {
	return kanban.TokenUsage{Source: "claude.result_top_level", InputTokens: new(int64(100)), UncachedInputTokens: new(int64(10)), OutputTokens: new(int64(8)), CacheReadTokens: new(int64(90)), CacheWriteTokens: new(int64(0))}
}

func TestClaudeUsageTranscriptExactInvocation(t *testing.T) {
	history := claudeRequestJSON("old", testUsageSession) + claudeCostJSON(testUsageSession, 11)
	for _, history := range []string{"", history} {
		path, cursor := setupClaudeUsageCursor(t, history)
		appendClaudeUsage(t, path, claudeRequestJSON("new-1", testUsageSession)+claudeRequestJSON("new-1", testUsageSession)+claudeRequestJSON("new-2", testUsageSession)+claudeTerminalJSON("new-1", testUsageSession, 5, 45, 0, 4)+claudeTerminalJSON("new-2", testUsageSession, 5, 45, 0, 4)+claudeTerminalJSON("new-2", testUsageSession, 5, 45, 0, 4)+claudeCostJSON(testUsageSession, 10))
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

func TestClaudeUsageTranscriptInterruptedTerminalSubset(t *testing.T) {
	path, cursor := setupClaudeUsageCursor(t, claudeRequestJSON("old", testUsageSession))
	provisional := strings.Replace(claudeTerminalJSON("new", testUsageSession, 900, 0, 0, 1), `"stop_reason":"end_turn"`, `"stop_reason":null`, 1)
	segment := claudeRequestJSON("old", testUsageSession) + claudeTerminalJSON("old", testUsageSession, 800, 0, 0, 20) + claudeRequestJSON("new", testUsageSession) + provisional + claudeTerminalJSON("new", testUsageSession, 5, 45, 3, 4) + claudeTerminalJSON("new", testUsageSession, 5, 45, 3, 4) + claudeRequestJSON("unfinished", testUsageSession) + `{"type":`
	appendClaudeUsage(t, path, segment)
	got := cursor.complete(kanban.TokenUsage{Source: "claude.assistant_observed", InputTokens: new(int64(900))}, testUsageSession)
	if got.Source != "claude.native_terminal_partial" || got.Reconciliation == nil || got.Reconciliation.NativeComplete || got.Reconciliation.NativeAttemptRecords != 2 || got.Reconciliation.NativeTerminalRequests != 1 || got.Reconciliation.CLIFinal != nil {
		t.Fatalf("bad partial: %+v / %+v", got, got.Reconciliation)
	}
	usageWant(t, got.InputTokens, 53)
	usageWant(t, got.OutputTokens, 4)
	usageWant(t, got.ModelRequests, 1)
}
func TestClaudeUsageTranscriptFinalConflictAndPartial(t *testing.T) {
	for _, tc := range []struct {
		name           string
		ordinary       int64
		unmatched      bool
		source, status string
		expected       int64
	}{
		{"stronger native", 20, false, "claude.native_terminal_partial", "conflict", 110},
		{"partial lower", 5, true, "claude.result_top_level", "cli_partial_native", 100},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, cursor := setupClaudeUsageCursor(t, "")
			seg := claudeRequestJSON("one", testUsageSession) + claudeTerminalJSON("one", testUsageSession, tc.ordinary, 90, 0, 8)
			if tc.unmatched {
				seg += claudeRequestJSON("two", testUsageSession)
			}
			appendClaudeUsage(t, path, seg)
			got := cursor.complete(finalClaudeUsage(), testUsageSession)
			if got.Source != tc.source || got.Reconciliation == nil || got.Reconciliation.Status != tc.status {
				t.Fatalf("bad reconciliation %+v / %+v", got, got.Reconciliation)
			}
			usageWant(t, got.InputTokens, tc.expected)
			usageWant(t, got.Reconciliation.CLIFinal.Input, 100)
			if tc.unmatched && got.ModelRequests != nil {
				t.Fatal("guessed all CLI requests")
			}
		})
	}
}
func TestClaudeUsageTranscriptConflictingDuplicateAndMissingIdentity(t *testing.T) {
	path, cursor := setupClaudeUsageCursor(t, "")
	appendClaudeUsage(t, path, claudeRequestJSON("one", testUsageSession)+claudeTerminalJSON("one", testUsageSession, 5, 10, 0, 3)+claudeTerminalJSON("one", testUsageSession, 6, 10, 0, 3)+claudeTerminalJSON("", testUsageSession, 30, 10, 0, 5)+claudeRequestJSON("two", testUsageSession)+claudeTerminalJSON("two", "other", 40, 10, 0, 5))
	got := cursor.complete(kanban.TokenUsage{}, testUsageSession)
	if got.ModelRequests != nil || got.InputTokens != nil || got.Reconciliation == nil || got.Reconciliation.NativeTerminalRequests != 0 {
		t.Fatalf("made up usage %+v", got)
	}
}

func TestClaudeUsageTranscriptResumedCumulativeCostAndAlias(t *testing.T) {
	old := claudeRequestJSON("old", testUsageSession) + claudeCostJSON(testUsageSession, 10)
	path, cursor := setupClaudeUsageCursor(t, old)
	request := strings.Replace(claudeRequestJSON("new", testUsageSession), `"id":"new"`, `"id":"new","usageID":"usage-new"`, 1)
	terminal := strings.Replace(claudeTerminalJSON("unused", testUsageSession, 10, 90, 0, 8), `"requestRef":"unused"`, `"usageID":"usage-new"`, 1)
	cumulative := strings.Replace(strings.Replace(claudeCostJSON(testUsageSession, 20), `"outputTokens":8`, `"outputTokens":16`, 1), `"cacheReadInputTokens":90`, `"cacheReadInputTokens":180`, 1)
	appendClaudeUsage(t, path, request+terminal+cumulative)
	got := cursor.complete(finalClaudeUsage(), testUsageSession)
	if got.Reconciliation == nil || got.Reconciliation.Status != "matched" || !got.Reconciliation.NativeComplete {
		t.Fatalf("bad audit %+v", got.Reconciliation)
	}
	usageWant(t, got.ModelRequests, 1)
	usageWant(t, got.Reconciliation.CostCurrent.Input, 200)
	usageWant(t, got.Reconciliation.CostPrevious.Input, 100)
	usageWant(t, got.Reconciliation.CostDelta.Input, 100)
	usageWant(t, got.InputTokens, 100)
}
