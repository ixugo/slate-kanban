package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"slate-kanban/internal/core/kanban"
)

func postPlanForTest(url string, id int64, body string) error {
	raw, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/call", "params": map[string]any{"name": "comment_card", "arguments": map[string]any{"card_id": id, "body": body}}})
	req, err := http.NewRequest("POST", url, bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer res.Body.Close()
	var out struct {
		Result *struct {
			IsError bool
			Content any
		}
		Error any
	}
	if err = json.NewDecoder(res.Body).Decode(&out); err != nil {
		return fmt.Errorf("status %d: %w", res.StatusCode, err)
	}
	if out.Result == nil || out.Result.IsError {
		return fmt.Errorf("tool error %+v %+v", out.Result, out.Error)
	}
	return nil
}

func TestAdvisoryClaudeCLI(t *testing.T) {
	for _, tc := range []struct{ name, script string }{
		{"empty", "exit 0"},
		{"natural text", "echo 'I inspected the project'"},
		{"malformed", "echo '{'"},
		{"nonzero", "exit 42"},
		{"legacy blocked", `emit blocked "do not post this" ""`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			log := installFakeClaude(t)
			script := strings.Replace(fakeClaudeScript, `emit plan "Plan from claude" ""`, tc.script, 1)
			if err := os.WriteFile(filepath.Join(filepath.Dir(log), "claude"), []byte(script), 0700); err != nil {
				t.Fatal(err)
			}
			core, human, board, flow := newDispatchTestBoard(t)
			card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Implement", ColumnID: flow.dev})
			job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
			run := dispatchRun{core: core, host: localDispatchHost, sessions: t.TempDir()}
			if err := run.handle(t.Context(), job, nil); err != nil {
				t.Fatal(err)
			}
			got := mustCard(t, core, card.ID)
			calls := readClaudeCalls(t, log)
			if len(calls) != 2 || calls[0].stage != "plan" || calls[1].stage != "develop" || got.ColumnID != flow.review {
				t.Fatalf("calls=%+v column=%d", calls, got.ColumnID)
			}
			for _, c := range got.Comments {
				if c.Body != "" && !strings.Contains(c.Body, "Implemented by claude") {
					t.Fatalf("fabricated comment %q", c.Body)
				}
			}
		})
	}
}

func TestAdvisoryAttemptsSurviveRestart(t *testing.T) {
	for _, cancelled := range []bool{false, true} {
		t.Run(fmt.Sprintf("cancel=%t", cancelled), func(t *testing.T) {
			core, human, board, flow := newDispatchTestBoard(t)
			card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Implement", ColumnID: flow.dev})
			job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
			plans, formal := 0, 0
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			host := func(_ context.Context, _ dispatchProfile, dir, prompt string, ro bool, s dispatchSession) (dispatchReply, error) {
				if s.history {
					return historyIDs(), nil
				}
				if ro {
					plans++
					if cancelled && plans == 1 {
						cancel()
						return dispatchReply{}, context.Canceled
					}
					return dispatchReply{}, errProviderBackoff
				}
				formal++
				return dispatchReply{}, errHostConnectivity
			}
			attempt := func(ctx context.Context) error {
				run := dispatchRun{core: core, host: host, sessions: t.TempDir()}
				return run.handle(ctx, job, nil)
			}
			err := attempt(ctx)
			if cancelled {
				if !errors.Is(err, errDispatchPlanSuperseded) || formal != 0 {
					t.Fatalf("cancellation: %v, formal=%d", err, formal)
				}
			} else if !errors.Is(err, errHostConnectivity) || formal != 1 {
				t.Fatalf("formal error ignored %v", err)
			}
			if _, err := core.AddComment(t.Context(), human, card.ID, "继续"); err != nil {
				t.Fatal(err)
			}
			if err := attempt(t.Context()); !errors.Is(err, errHostConnectivity) || plans != 1 {
				t.Fatalf("repeated plan: %d %v", plans, err)
			}
			got := mustCard(t, core, card.ID)
			desc := "Updated acceptance criteria"
			if _, err := core.UpdateCard(t.Context(), human, card.ID, kanban.UpdateCardInput{Description: &desc, Version: &got.Version}); err != nil {
				t.Fatal(err)
			}
			if err := attempt(t.Context()); !errors.Is(err, errHostConnectivity) || plans != 2 {
				t.Fatalf("changed requirements: %d %v", plans, err)
			}
		})
	}
}

func TestAdvisoryMCPOnlyActualComment(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Implement", ColumnID: flow.dev})
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	var url string
	run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, _, prompt string, ro bool, s dispatchSession) (dispatchReply, error) {
		if ro {
			url = s.planURL
			if strings.Contains(prompt, "Outcome must be") || !strings.Contains(prompt, "comment_card") {
				t.Fatal(prompt)
			}
			if postPlanForTest(url, card.ID+1, "foreign") == nil {
				t.Fatal("accepted foreign card")
			}
			for range 2 {
				if err := postPlanForTest(url, card.ID, "real implementation plan"); err != nil {
					t.Fatal(err)
				}
			}
			if postPlanForTest(url, card.ID, "different") == nil {
				t.Fatal("second post accepted")
			}
			return dispatchReply{Outcome: "plan", Summary: "obsolete stdout"}, errHostExit
		}
		if !strings.Contains(prompt, "real implementation plan") || strings.Contains(prompt, "obsolete stdout") {
			t.Fatal("wrong plan source")
		}
		if postPlanForTest(url, card.ID, "late") == nil {
			t.Fatal("capability still active")
		}
		return dispatchReply{Outcome: outcomeReported, Summary: "Delivered", Items: "- [x] Done"}, nil
	}}
	if err := run.handle(t.Context(), job, nil); err != nil {
		t.Fatal(err)
	}
	n := 0
	for _, c := range mustCard(t, core, card.ID).Comments {
		if c.Body == "real implementation plan" {
			n++
		}
	}
	if n != 1 {
		t.Fatal(n)
	}
}

func TestAdvisoryCLIArguments(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("shell fixtures")
	}
	for _, host := range []string{"codex", "claude", "pi", "on-my-pi"} {
		t.Run(host, func(t *testing.T) {
			bin := t.TempDir()
			t.Setenv("PATH", bin+":/bin:/usr/bin")
			t.Setenv("HOME", bin)
			name := host
			if name == "on-my-pi" {
				name = "omp"
			}
			if err := os.WriteFile(filepath.Join(bin, name), []byte(`#!/bin/sh
printf '%s\n' "$@" > "$HOME/args"
for arg in "$@"; do case "$arg" in *slate-plan.ts) cat "$arg" >> "$HOME/args";; esac; done
echo 'plain answer'
`), 0700); err != nil {
				t.Fatal(err)
			}
			const url = "http://127.0.0.1:9999/fixture"
			if _, err := localDispatchHost(t.Context(), testDispatchProfile(host), bin, "advisory", true, dispatchSession{planURL: url}); err != nil {
				t.Fatal(err)
			}
			raw, err := os.ReadFile(filepath.Join(bin, "args"))
			if err != nil {
				t.Fatal(err)
			}
			args := string(raw)
			for _, bad := range []string{"--output-schema", "--output-last-message", "--dangerously", "--permission-mode\nplan"} {
				if strings.Contains(args, bad) {
					t.Fatal(args)
				}
			}
			required := map[string]string{"codex": "read-only", "claude": "mcp__slate__comment_card", "pi": "read,grep,find,ls,comment_card", "on-my-pi": "read,grep,find,ls,comment_card"}
			for _, want := range []string{url, "comment_card", required[host]} {
				if !strings.Contains(args, want) {
					t.Fatalf("missing %q: %s", want, args)
				}
			}
		})
	}
}

func TestAdvisoryReviewFailureCannotApprove(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, dir := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, dir, "feature.txt", "pending review")
	before := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	job := dispatchJob{id: card.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	plans, reviews := 0, 0
	run := dispatchRun{core: core, sessions: t.TempDir(), host: func(_ context.Context, _ dispatchProfile, _, prompt string, ro bool, s dispatchSession) (dispatchReply, error) {
		if s.history {
			return historyIDs(), nil
		}
		if ro {
			plans++
			if !strings.Contains(prompt, "short review plan") {
				t.Fatal("wrong phase")
			}
			return dispatchReply{Outcome: "passed", Summary: "not an approval"}, errHostExit
		}
		reviews++
		if strings.Contains(prompt, "not an approval") || !strings.Contains(prompt, "Outcome must be passed, failed or waiting.") {
			t.Fatal("unsafe review prompt")
		}
		return dispatchReply{Outcome: "plan", Summary: "not a review"}, nil
	}}
	for range 2 {
		if err := run.handle(t.Context(), job, nil); !errors.Is(err, errUnconfirmedRun) {
			t.Fatalf("bad formal review passed: %v", err)
		}
	}
	got := mustCard(t, core, card.ID)
	if got.Done || got.ColumnID != flow.review || got.ClaimActive || plans != 1 || reviews != 2 || mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != before {
		t.Fatalf("plans=%d reviews=%d card=%+v", plans, reviews, got.Card)
	}
}
