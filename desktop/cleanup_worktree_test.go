package desktop

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/web/mcpapi"
)

func TestCleanupEndpointRequiresNativeLocalCapability(t *testing.T) {
	calls := 0
	run := func(_ context.Context, id int64, action, token string) ([]byte, error) {
		calls++
		if id != 42 || action != "cleanup-archive" || token != "approved" {
			t.Fatalf("unexpected cleanup command %d %q %q", id, action, token)
		}
		return json.Marshal(map[string]string{"status": "cleaned"})
	}
	const origin = "http://127.0.0.1:7070"
	const endpoint = "/.slate-desktop/private/cleanup"
	handler := wrapCleanup(origin, endpoint, run, http.NotFoundHandler())
	body := []byte(`{"card_id":42,"action":"cleanup-archive","preview_token":"approved"}`)
	for _, test := range []struct {
		name, method, path, origin, peer string
		status                           int
	}{
		{"browser without capability", "POST", "/api/v1/worktree/cleanup", origin, "127.0.0.1:1234", 404},
		{"remote peer", "POST", endpoint, origin, "192.0.2.1:1234", 404},
		{"wrong origin", "POST", endpoint, "http://example.test", "127.0.0.1:1234", 404},
		{"get request", "GET", endpoint, origin, "127.0.0.1:1234", 404},
		{"native approval", "POST", endpoint, origin, "127.0.0.1:1234", 200},
	} {
		t.Run(test.name, func(t *testing.T) {
			request := httptest.NewRequest(test.method, origin+test.path, bytes.NewReader(body))
			request.Header.Set("Origin", test.origin)
			request.RemoteAddr = test.peer
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, request)
			if response.Code != test.status {
				t.Fatalf("status %d, want %d: %s", response.Code, test.status, response.Body)
			}
		})
	}
	if calls != 1 {
		t.Fatalf("cleanup invoked %d times", calls)
	}
}

func TestCleanupReconcilesVerifiedReceiptAfterRestart(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	head := mergeTestCommit(t, source, "feature", "reviewed")
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "tester"}
	held, err := core.ClaimCard(t.Context(), actor, card.ID, kanban.ClaimCardInput{EngineerID: board.Engineers[2].ID})
	if err != nil {
		t.Fatal(err)
	}
	approval, err := core.AddComment(t.Context(), actor, card.ID, approvalLine(card.BaseSHA, head))
	if err != nil {
		t.Fatal(err)
	}
	api, stopAPI := mcpapi.New(core, "test")
	defer stopAPI()
	server := httptest.NewServer(mcpapi.WithLocalTools(api.Handler(), localAgentTools(core, &dispatchTranscripts{}, nil)))
	defer server.Close()
	client := mcp.NewClient(&mcp.Implementation{Name: "cleanup-test", Version: "1"}, nil)
	session, err := client.Connect(t.Context(), &mcp.StreamableClientTransport{Endpoint: server.URL + "?name=tester"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer session.Close()
	check := func(name string, args any) *mcp.CallToolResult {
		t.Helper()
		reply, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err != nil || reply.IsError {
			t.Fatalf("%s: %+v %v", name, reply, err)
		}
		return reply
	}
	check("merge_card", mcpapi.MergeRequest{CardID: card.ID, Version: held.Version, Approval: approval.ID, Base: card.BaseSHA, Head: head})
	tip := mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD")
	if tip == card.BaseSHA {
		t.Fatal("merge did not publish")
	}
	// Publishing alone does not authorise removal. A different candidate
	// checkout must never be removed even after the card is delivered.
	other := filepath.Join(filepath.Dir(source), "unrelated")
	mergeTestGit(t, board.ProjectPath, "worktree", "add", "--detach", other, tip)
	reconcileWorktreeCleanups(t.Context(), core)
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("premature cleanup: %v", err)
	}
	detail, err := core.GetCardDetail(t.Context(), card.ID)
	if err != nil {
		t.Fatal(err)
	}
	lock := mergeTestGit(t, source, "rev-parse", "--path-format=absolute", "--git-path", "index") + ".lock"
	if err := os.WriteFile(lock, nil, 0600); err != nil {
		t.Fatal(err)
	}
	check("finish_card", map[string]any{"card_id": card.ID, "version": detail.Version, "summary": "reviewed", "merged_commits": []string{tip[:6]}})
	status := func() string {
		t.Helper()
		data, err := runWorktreeCleanup(core)(t.Context(), card.ID, "cleanup-status", "")
		if err != nil {
			return "busy"
		}
		var state struct {
			Status string `json:"status"`
			Reason string `json:"reason"`
		}
		if err := json.Unmarshal(data, &state); err != nil {
			t.Fatal(err)
		}
		return state.Status
	}
	if got := status(); got != "blocked" {
		t.Fatalf("MCP handoff did not try cleanup immediately: %s", got)
	}
	receiptPath := filepath.Join(board.ProjectPath, ".git", "slate-integrations", fmt.Sprintf("%d-%d.json", card.ID, approval.ID))
	readReceipt := func() (cleaned bool, cleanupError string) {
		t.Helper()
		data, err := os.ReadFile(receiptPath)
		if err != nil {
			t.Fatal(err)
		}
		var receipt struct {
			Cleaned      bool   `json:"cleaned"`
			CleanupError string `json:"cleanup_error"`
		}
		if err := json.Unmarshal(data, &receipt); err != nil {
			t.Fatal(err)
		}
		return receipt.Cleaned, receipt.CleanupError
	}
	if cleaned, reason := readReceipt(); cleaned || reason == "" {
		t.Fatalf("MCP handoff did not persist its immediate blocked cleanup: cleaned=%v reason=%q", cleaned, reason)
	}

	if err := os.Remove(lock); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := startWorktreeCleanupReconciler(ctx, core)
	defer func() { cancel(); <-done }()
	// The integration script atomically replaces its receipt. Reading it
	// does not take the repository lock: cleanup-status would compete with
	// the startup attempt and could defer recovery until the two-minute scan.
	after := time.Now().Add(cleanupAttemptTimeout + 10*time.Second)
	for {
		cleaned, reason := readReceipt()
		if cleaned {
			break
		}
		if time.Now().After(after) {
			t.Fatalf("startup did not recover pending cleanup: %q", reason)
		}
		time.Sleep(100 * time.Millisecond)
	}
	// All cleanup actions precede the cleaned receipt. Join the background
	// worker before the official status call so its script releases the lock.
	cancel()
	<-done
	if got := status(); got != "cleaned" {
		t.Fatalf("official status after recovery: %s", got)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("owned checkout remains %v", err)
	}
	if _, err := os.Stat(other); err != nil {
		t.Fatalf("unrelated checkout removed %v", err)
	}
	if mergeTestGit(t, board.ProjectPath, "rev-parse", "HEAD") != tip {
		t.Fatal("delivered target changed")
	}
	reconcileWorktreeCleanups(t.Context(), core)
	if len(pendingCleanupReceipts(t.Context(), board.ProjectPath)) != 0 {
		t.Fatal("completed receipt remains pending")
	}
}

func TestCleanupFenceRejectsReopenedCardAfterLocks(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, source := newMergeTestCard(t, core, human, board, flow)
	head := mergeTestCommit(t, source, "feature", "reviewed")
	actor := kanban.Actor{Kind: kanban.ActorAgent, Name: "tester"}
	held, err := core.ClaimCard(t.Context(), actor, card.ID, kanban.ClaimCardInput{EngineerID: board.Engineers[2].ID})
	if err != nil {
		t.Fatal(err)
	}
	approval, err := core.AddComment(t.Context(), actor, card.ID, approvalLine(card.BaseSHA, head))
	if err != nil {
		t.Fatal(err)
	}
	tools := localAgentTools(core, &dispatchTranscripts{}, nil)
	merged, err := tools.Merge(t.Context(), actor, mcpapi.MergeRequest{CardID: card.ID, Version: held.Version, Approval: approval.ID, Base: card.BaseSHA, Head: head})
	if err != nil {
		t.Fatal(err)
	}
	receipt := merged.(integrationReceipt)
	delivered, err := core.FinishCard(t.Context(), actor, card.ID, kanban.FinishCardInput{Version: &held.Version, Summary: "reviewed", MergedCommits: receipt.MergedCommits})
	if err != nil {
		t.Fatal(err)
	}
	check := cleanupFence(t.Context(), core, board.ProjectPath, delivered)
	called := 0
	_, err = runIntegrateChecked(t.Context(), board.ProjectPath, delivered, 0, func() error {
		called++
		if called == 1 {
			if _, err := core.ReviewDelivery(t.Context(), human, card.ID, kanban.DeliveryReviewInput{Decision: "return", Reason: "needs another change", Version: &delivered.Version}); err != nil {
				t.Fatal(err)
			}
		}
		return check()
	}, "cleanup-reconcile")
	if called != 1 || err == nil || !strings.Contains(err.Error(), "card changed") {
		t.Fatalf("stale cleanup: called=%d err=%v", called, err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("reopened checkout disappeared: %v", err)
	}
	if mergeTestGit(t, board.ProjectPath, "rev-parse", card.Branch) != head {
		t.Fatal("reopened branch was deleted")
	}
}
