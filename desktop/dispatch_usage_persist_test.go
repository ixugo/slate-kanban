package desktop

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func TestLocalDispatchHostPersistsUsageAfterFailureAndRetry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX synthetic host")
	}
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Usage", ColumnID: flow.dev})
	bin := t.TempDir()
	t.Setenv("HOME", bin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	const script = `#!/bin/sh
cat >/dev/null
printf '%s\n' '{"type":"turn.completed","usage":{"input_tokens":100,"cached_input_tokens":40,"output_tokens":20,"reasoning_output_tokens":5}}'
# A caller receiving malformed receipts has already spent these tokens.
if [ "$BAD_RECEIPT" = "1" ]; then exit 7; fi
while [ "$#" -gt 0 ]; do
 if [ "$1" = "--output-last-message" ]; then
   printf '%s' '{"outcome":"blocked","summary":"Missing evidence","items":""}' > "$2"
   exit 0
 fi
 shift
done
exit 7
`
	if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	key := dispatchTranscriptKey{board.ID, card.ID}
	t.Setenv("BAD_RECEIPT", "1")
	ctx := withDispatchUsage(t.Context(), core, key, "development")
	if _, err := localDispatchHost(ctx, testDispatchProfile("codex"), bin, "secret fixture", true, dispatchSession{}); err == nil {
		t.Fatal("fixture must fail")
	}
	t.Setenv("BAD_RECEIPT", "0")
	ctx = withDispatchUsage(t.Context(), core, key, "context")
	if _, err := localDispatchHost(ctx, testDispatchProfile("codex"), bin, "secret fixture", true, dispatchSession{}); err != nil {
		t.Fatal(err)
	}
	got, err := core.TokenUsageSummary(t.Context(), human, kanban.TokenUsageFilter{CardID: card.ID})
	if err != nil {
		t.Fatal(err)
	}
	if got.Total.Runs != 2 || got.Total.KnownRuns != 2 || got.Total.InputTokens == nil || *got.Total.InputTokens != 200 || *got.Total.OutputTokens != 40 || *got.Total.CacheReadTokens != 80 || *got.Total.ReasoningTokens != 10 || len(got.Groups) != 2 {
		t.Fatalf("usage not persisted once per host attempt: %+v", got)
	}
}
