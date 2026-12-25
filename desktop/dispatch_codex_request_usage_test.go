package desktop

import (
	"database/sql"
	"encoding/json/v2"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slate-kanban/internal/core/kanban"
	"strings"
	"testing"
	"time"
)

const codexFixtureSession = "01a2a766-c8af-7621-aafe-edcb4ebf3a78"
const codexFixtureTurn = "01a2a766-cfb5-7f92-b605-af624f552519"
const codexFixtureNextTurn = "01a2a767-c5d8-7e33-ae48-13305739974b"

func codexFixture(t *testing.T) (cwd, config, path string) {
	t.Helper()
	base, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	cwd = filepath.Join(base, "project")
	config = filepath.Join(base, "codex")
	path = filepath.Join(config, "sessions", "2026", "12", "24", "rollout-test-"+codexFixtureSession+".jsonl")
	for _, dir := range []string{cwd, filepath.Dir(path)} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
	}
	db, err := sql.Open("sqlite", filepath.Join(config, "state_1.sqlite"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	if _, err := db.Exec("CREATE TABLE threads (id TEXT PRIMARY KEY, rollout_path TEXT NOT NULL)"); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec("INSERT INTO threads VALUES (?,?)", codexFixtureSession, path); err != nil {
		t.Fatal(err)
	}
	return
}

func codexFixtureHeader(t *testing.T, cwd string, at time.Time) string {
	t.Helper()
	data, err := json.Marshal(map[string]any{"type": "session_meta", "timestamp": at.Format(time.RFC3339Nano), "payload": map[string]any{"id": codexFixtureSession, "cwd": cwd, "timestamp": at.Format(time.RFC3339Nano)}})
	if err != nil {
		t.Fatal(err)
	}
	return string(data) + "\n"
}

func codexFixtureRecord(t *testing.T, id, turn, model string, delta, total, thread int64, at time.Time) string {
	t.Helper()
	usage := func(n int64) map[string]int64 {
		return map[string]int64{"input_tokens": 10 * n, "cached_input_tokens": 5 * n, "cache_write_input_tokens": 0, "output_tokens": 2 * n, "reasoning_output_tokens": n, "total_tokens": 12 * n}
	}
	body, err := json.Marshal(map[string]any{"type": "token_usage_record", "timestamp": at.Format(time.RFC3339Nano),
		"payload": map[string]any{"session_id": codexFixtureSession, "thread_id": codexFixtureSession, "turn_id": turn, "root_turn_id": turn, "response_id": id, "model": model, "usage": usage(delta), "turn_token_usage": usage(total), "thread_token_usage": usage(thread)}})
	if err != nil {
		t.Fatal(err)
	}
	return string(body) + "\n"
}

func codexFixtureWrite(t *testing.T, path, data string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

func codexFixtureAppend(t *testing.T, path, data string) {
	t.Helper()
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = file.WriteString(data); err != nil {
		t.Fatal(err)
	}
	if err = file.Close(); err != nil {
		t.Fatal(err)
	}
}

func codexFixtureFinal(n int64) dispatchUsage {
	return dispatchUsage{Source: "codex.turn_completed", InputTokens: new(10 * n), CacheReadTokens: new(5 * n),
		CacheWriteTokens: new(int64(0)), OutputTokens: new(2 * n), ReasoningTokens: new(n)}
}

func codexFixtureEvents() string {
	return fmt.Sprintf("{\"type\":\"thread.started\",\"thread_id\":%q}\n", codexFixtureSession)
}

func TestCodexUsageExactNewSession(t *testing.T) {
	cwd, config, path := codexFixture(t)
	c := beginCodexUsageCursor(cwd, config, "")
	at := c.startedAt.Add(time.Second)
	first := codexFixtureRecord(t, "one", codexFixtureTurn, "actual-one", 1, 1, 1, at)
	second := codexFixtureRecord(t, "two", codexFixtureTurn, "actual-two", 1, 2, 2, at)
	zero := codexFixtureRecord(t, "zero", codexFixtureTurn, "no-usage", 0, 2, 2, at)
	codexFixtureWrite(t, path, codexFixtureHeader(t, cwd, at)+first+first+second+zero)
	got := c.complete(codexFixtureFinal(2), codexFixtureEvents())
	if got.ModelRequests == nil || *got.ModelRequests != 2 || got.ActualModel != "actual-one, actual-two" {
		t.Fatalf("%+v", got)
	}
}

func TestCodexUsageResumeAndRestartOnlyCountsAppend(t *testing.T) {
	cwd, config, path := codexFixture(t)
	old := time.Now().Add(-time.Hour)
	first := codexFixtureRecord(t, "prior", codexFixtureTurn, "old-model", 3, 3, 3, old)
	codexFixtureWrite(t, path, codexFixtureHeader(t, cwd, old)+first)
	for _, test := range []struct {
		turn           string
		previous       int64
		expectedThread int64
	}{
		{codexFixtureNextTurn, 3, 4},
		{"01a2a768-cfb5-7f92-b605-af624f552519", 4, 1}, // provider thread counter reset
	} {
		c := beginCodexUsageCursor(cwd, config, codexFixtureSession)
		if c == nil || c.baseline.threadTotal[0] != 10*test.previous {
			t.Fatalf("missing resume baseline: %+v", c)
		}
		at := c.startedAt.Add(time.Second)
		codexFixtureAppend(t, path, codexFixtureRecord(t, "current-"+test.turn, test.turn, "actual", 1, 1, test.expectedThread, at))
		got := c.complete(codexFixtureFinal(1), codexFixtureEvents())
		if got.ModelRequests == nil || *got.ModelRequests != 1 || got.ActualModel != "actual" {
			t.Fatalf("resume %+v", got)
		}
	}
}

func TestCodexUsageUnknownWhenEvidenceIncomplete(t *testing.T) {
	for _, test := range []string{"missing_response", "wrong_session", "wrong_thread_start", "wrong_cwd", "wrong_header_id", "outside_index", "missing_usage", "conflict", "duplicate_conflict", "old_timestamp", "missing_final", "other_turn", "truncated", "replaced_resume", "missing_records"} {
		t.Run(test, func(t *testing.T) {
			cwd, config, path := codexFixture(t)
			prior := ""
			if test == "replaced_resume" {
				old := time.Now().Add(-time.Hour)
				codexFixtureWrite(t, path, codexFixtureHeader(t, cwd, old)+codexFixtureRecord(t, "prior", codexFixtureTurn, "old", 1, 1, 1, old))
				prior = codexFixtureSession
			}
			c := beginCodexUsageCursor(cwd, config, prior)
			if c == nil {
				t.Fatal("missing cursor")
			}
			at := c.startedAt.Add(time.Second)
			line := codexFixtureRecord(t, "one", codexFixtureTurn, "actual", 1, 1, 1, at)
			header := codexFixtureHeader(t, cwd, at)
			events := codexFixtureEvents()
			usage := codexFixtureFinal(1)
			switch test {
			case "missing_response":
				line = strings.Replace(line, `"response_id":"one"`, `"response_id":""`, 1)
			case "wrong_session":
				line = strings.Replace(line, `"session_id":"`+codexFixtureSession+`"`, `"session_id":"elsewhere"`, 1)
			case "wrong_thread_start":
				events = strings.Replace(events, codexFixtureSession, codexFixtureTurn, 1)
			case "wrong_cwd":
				header = codexFixtureHeader(t, config, at)
			case "wrong_header_id":
				header = strings.Replace(header, codexFixtureSession, codexFixtureTurn, 1)
			case "outside_index":
				db, err := sql.Open("sqlite", filepath.Join(config, "state_1.sqlite"))
				if err != nil {
					t.Fatal(err)
				}
				outside := filepath.Join(cwd, "rollout-outside-"+codexFixtureSession+".jsonl")
				codexFixtureWrite(t, outside, header+line)
				if _, err = db.Exec("UPDATE threads SET rollout_path=? WHERE id=?", outside, codexFixtureSession); err != nil {
					t.Fatal(err)
				}
				_ = db.Close()
			case "missing_usage":
				line = strings.Replace(line, `"cache_write_input_tokens":0,`, "", 1)
			case "conflict":
				usage = codexFixtureFinal(2)
			case "duplicate_conflict":
				line += codexFixtureRecord(t, "one", codexFixtureTurn, "different", 1, 1, 1, at)
			case "old_timestamp":
				line = codexFixtureRecord(t, "one", codexFixtureTurn, "actual", 1, 1, 1, c.startedAt.Add(-time.Second))
			case "missing_final":
				usage.CacheReadTokens = nil
			case "other_turn":
				line += codexFixtureRecord(t, "two", codexFixtureNextTurn, "actual", 1, 2, 2, at)
			case "truncated":
				line = strings.TrimSuffix(line, "\n")
			case "replaced_resume":
				if err := os.Rename(path, path+".old"); err != nil {
					t.Fatal(err)
				}
			case "missing_records":
				line = ""
			}
			codexFixtureWrite(t, path, header+line)
			got := c.complete(usage, events)
			if got.ModelRequests != nil || got.ActualModel != "" {
				t.Fatalf("invalid evidence counted: %+v", got)
			}
		})
	}
}

func TestCodexUsageRejectsHistoricalResponseReplayedIntoAppend(t *testing.T) {
	cwd, config, path := codexFixture(t)
	old := time.Now().Add(-time.Hour)
	codexFixtureWrite(t, path, codexFixtureHeader(t, cwd, old)+codexFixtureRecord(t, "prior", codexFixtureTurn, "old", 1, 1, 1, old))
	c := beginCodexUsageCursor(cwd, config, codexFixtureSession)
	if c == nil {
		t.Fatal("missing resume cursor")
	}
	codexFixtureAppend(t, path, codexFixtureRecord(t, "prior", codexFixtureNextTurn, "actual", 1, 1, 2, c.startedAt.Add(time.Second)))
	if got := c.complete(codexFixtureFinal(1), codexFixtureEvents()); got.ModelRequests != nil {
		t.Fatal("counted historical response replay")
	}
}

func TestCodexUsageLocalHostPersistsReportedRequests(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX synthetic CLI")
	}
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Usage", ColumnID: flow.dev})
	cwd, config, path := codexFixture(t)
	bin := t.TempDir()
	t.Setenv("CODEX_HOME", config)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	t.Setenv("FAKE_ROLLOUT", path)
	t.Setenv("FAKE_STDOUT", codexFixtureEvents())
	script := `#!/bin/sh
cat >/dev/null
if [ "$APPEND" = 1 ]; then printf '%s' "$FAKE_ROLLOUT_CONTENT" >> "$FAKE_ROLLOUT"; else printf '%s' "$FAKE_ROLLOUT_CONTENT" > "$FAKE_ROLLOUT"; fi
printf '%s' "$FAKE_STDOUT"
printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":10,"cached_input_tokens":5,"cache_write_input_tokens":0,"output_tokens":2,"reasoning_output_tokens":1}}'
while [ "$#" -gt 0 ]; do
 if [ "$1" = "--output-last-message" ]; then
   printf '%s' '{"outcome":"blocked","summary":"fixture","items":""}' > "$2"
   exit 0
 fi
 shift
done
exit 7
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	session := dispatchSession{dir: t.TempDir()}
	for i, turn := range []string{codexFixtureTurn, codexFixtureNextTurn} {
		at := time.Now().Add(time.Second)
		content := codexFixtureRecord(t, fmt.Sprintf("response-%d", i), turn, "actual", 1, 1, int64(i+1), at)
		if i == 0 {
			content = codexFixtureHeader(t, cwd, at) + content
			t.Setenv("APPEND", "0")
		} else {
			t.Setenv("APPEND", "1")
		}
		t.Setenv("FAKE_ROLLOUT_CONTENT", content)
		ctx := withDispatchUsage(t.Context(), core, dispatchTranscriptKey{board.ID, card.ID}, "development")
		if _, err := localDispatchHost(ctx, testDispatchProfile("codex"), cwd, "fixture", true, session); err != nil {
			t.Fatal(err)
		}
	}
	got, err := core.TokenUsageSummary(t.Context(), human, kanban.TokenUsageFilter{CardID: card.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got.Total.Runs != 2 || got.Total.ModelRequests == nil || *got.Total.ModelRequests != 2 || *got.Total.InputTokens != 20 || len(got.Groups) != 1 || got.Groups[0].ActualModel != "actual" {
		t.Fatalf("usage ledger: %+v", got)
	}
}

func TestCodexAppServerConfirmedNativeSubsetNotFullUsage(t *testing.T) {
	cwd, config, path := codexFixture(t)
	c := beginCodexUsageCursor(cwd, config, "")
	at := c.startedAt.Add(time.Second)
	first := codexFixtureRecord(t, "response-one", codexFixtureTurn, "actual", 1, 1, 1, at)
	second := codexFixtureRecord(t, "response-two", codexFixtureTurn, "actual", 1, 2, 2, at)
	codexFixtureWrite(t, path, codexFixtureHeader(t, cwd, at)+first+first+second)
	got := c.complete(kanban.TokenUsage{Source: "unknown"}, codexFixtureEvents(), true)
	if got.Source != "codex.native_terminal_partial" || got.ModelRequests == nil || *got.ModelRequests != 2 || got.InputTokens == nil || *got.InputTokens != 20 || got.Reconciliation == nil || got.Reconciliation.NativeComplete {
		t.Fatalf("not explicit confirmed partial: %+v", got)
	}
}
