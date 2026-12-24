package desktop

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"slate-kanban/internal/core/kanban"
	"slate-kanban/internal/core/kanban/stores/blobfs"
)

// Actual pinned SDK client negotiates the current stateless protocol. The old
// HTTP-wide review mutex serializes an open subscriptions/listen stream with
// the subsequent tools/call, whose client request therefore times out.
func TestReviewMCPCurrentProtocolDoesNotBlockSubmit(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, dir := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, dir, "feature.txt", "implementation")
	job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	run := dispatchRun{core: core, sessions: t.TempDir(), structuredReceipts: true, host: func(ctx context.Context, _ dispatchProfile, _, _ string, _ bool, s dispatchSession) (dispatchReply, error) {
		client := mcp.NewClient(&mcp.Implementation{Name: "fixture", Version: "1"}, &mcp.ClientOptions{ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) {}})
		callCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		defer cancel()
		cs, err := client.Connect(callCtx, &mcp.StreamableClientTransport{Endpoint: s.reviewURL}, &mcp.ClientSessionOptions{ProtocolVersion: "2026-07-28"})
		if err != nil {
			return dispatchReply{}, err
		}
		defer cs.Close()
		// A client explicitly requesting notifications must also receive a
		// bounded empty subscription acknowledgement (static tool set).
		request, err := http.NewRequestWithContext(callCtx, http.MethodPost, s.reviewURL, strings.NewReader(`{"jsonrpc":"2.0","id":99,"method":"subscriptions/listen","params":{"_meta":{"io.modelcontextprotocol/protocolVersion":"2026-07-28","io.modelcontextprotocol/clientInfo":{"name":"fixture","version":"1"},"io.modelcontextprotocol/clientCapabilities":{}},"notifications":{"toolsListChanged":true}}}`))
		if err != nil {
			return dispatchReply{}, err
		}
		request.Header.Set("Mcp-Protocol-Version", "2026-07-28")
		request.Header.Set("Mcp-Method", "subscriptions/listen")
		request.Header.Set("Content-Type", "application/json")
		request.Header.Set("Accept", "application/json, text/event-stream")
		resp, err := http.DefaultClient.Do(request)
		if err != nil {
			return dispatchReply{}, err
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || resp.StatusCode != 200 || !strings.Contains(string(body), "subscriptions/acknowledged") {
			return dispatchReply{}, fmt.Errorf("explicit subscription did not finish: HTTP %d %v %s", resp.StatusCode, err, body)
		}
		// Keep a separate incomplete protocol POST open. The old HTTP-wide
		// gate would block submit_result while SDK is reading that body.
		readURL, _ := url.Parse(s.reviewURL)
		conn, err := net.DialTimeout("tcp", readURL.Host, time.Second)
		if err != nil {
			return dispatchReply{}, err
		}
		defer conn.Close()
		_, err = fmt.Fprintf(conn, "POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nContent-Length: 100\r\n\r\n{", readURL.Path, readURL.Host)
		if err != nil {
			return dispatchReply{}, err
		}
		kind := "defect"
		receipt := structuredDispatchReceipt{Version: 2, Outcome: "failed", Summary: "Current SDK actual defect", Evidence: "Verified synthetic failure", ReturnKind: &kind, Blockers: []kanban.ReworkItem{{ID: "R1-01", Text: "Current SDK verified defect"}}}
		result, err := cs.CallTool(callCtx, &mcp.CallToolParams{Name: "submit_result", Arguments: receipt})
		if err != nil {
			return dispatchReply{}, err
		}
		if result.IsError {
			t.Fatalf("submit rejected: %+v", result)
		}
		return dispatchReply{}, nil
	}, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		return dispatchReply{}, nil
	}}
	var block *dispatchBlock
	if err := run.handle(t.Context(), job, &block); err != nil {
		t.Fatalf("review submission blocked by protocol stream: %v", err)
	}
	got := mustCard(t, core, card.ID)
	if got.ColumnID != flow.dev || got.ClaimActive {
		t.Fatalf("failed review not handed back: col=%d claim=%v", got.ColumnID, got.ClaimActive)
	}
}

// A native JSON result cannot close the private endpoint or hand off while
// Claude is still running without a completed MCP request.
func TestNativeMCPUnavailableFinalJSONDoesNotTriggerHandoff(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	fixture := t.TempDir()
	t.Setenv("SLATE_MCP_FALLBACK_FIXTURE", fixture)
	t.Setenv("PATH", fixture+string(os.PathListSeparator)+os.Getenv("PATH"))
	core, human, board, flow := newDispatchTestBoard(t, kanban.WithResources(blobfs.New(t.TempDir()), blobfs.New(t.TempDir())))
	card, dir := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, dir, "feature.txt", "implementation")
	if err := os.WriteFile(filepath.Join(fixture, "proof.png"), syntheticReviewPNG(t), 0600); err != nil {
		t.Fatal(err)
	}
	script := `#!/usr/bin/env python3
import sys,os,pathlib,socket,json,urllib.parse,re,shutil
p=pathlib.Path(os.environ['SLATE_MCP_FALLBACK_FIXTURE']);argv=sys.argv[1:];prompt=sys.stdin.read()
(p/'calls').write_text((p/'calls').read_text()+'x' if (p/'calls').exists() else 'x')
sid=argv[argv.index('--session-id')+1] if '--session-id' in argv else argv[argv.index('--resume')+1]
url=urllib.parse.urlparse(json.loads(argv[argv.index('--mcp-config')+1])['mcpServers']['slate']['url'])
staging=json.loads(re.search(r'directly in ("[^"]+")',prompt).group(1));shots=[]
for i in range(7):
 name='proof%d.png'%i;shutil.copy(p/'proof.png',pathlib.Path(staging)/name);shots.append(dict(filename=name,caption='Actual synthetic screenshot %d'%i))
# Deliberately leave an incomplete local MCP HTTP exchange open; it cannot
# reach the actual submit_result handler. The genuine fallback stays typed.
s=socket.create_connection((url.hostname,url.port),timeout=2);s.settimeout(20)
s.sendall(('POST %s HTTP/1.1\r\nHost: %s\r\nContent-Type: application/json\r\nAccept: application/json, text/event-stream\r\nContent-Length: 100\r\n\r\n{'%(url.path,url.netloc)).encode())
r=dict(version=2,outcome='failed',summary='Actual fallback verified failure',solution='',evidence='Independent synthetic failure evidence',risks='',preview='Current preview',task_items=None,blockers=[dict(id='R1-01',text='Verified fallback defect')],replies=None,return_kind='defect',delivery_scope=None,regression=None,screenshots=shots,tests=None,decision_replies=None,runtime_screenshot_deferral=None)
print(json.dumps(dict(type='result',subtype='success',is_error=False,session_id=sid,result=json.dumps(r))),flush=True)
s.settimeout(3)
try:
 data=s.recv(1024)
 assert data!=b'', 'endpoint closed early by native output'
except socket.timeout: pass
finally:s.close()
(p/'private-stayed-open').write_text('yes')
`
	if err := os.WriteFile(filepath.Join(fixture, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	run := dispatchRun{core: core, sessions: t.TempDir(), host: localDispatchHost, structuredReceipts: true, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		return dispatchReply{}, nil
	}}
	job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	var block *dispatchBlock
	if err := run.handle(ctx, job, &block); err == nil {
		t.Fatal("native JSON bypassed mandatory MCP receipt")
	}
	got := mustCard(t, core, card.ID)
	body := lastDesktopComment(got)
	if got.ColumnID != flow.review || got.ClaimActive || strings.Contains(body, "Actual fallback verified failure") || strings.Contains(body, "/api/v1/attachments/") {
		t.Fatalf("native JSON bypassed MCP: col=%d body=%q", got.ColumnID, body)
	}
	if calls, err := os.ReadFile(filepath.Join(fixture, "calls")); err != nil || string(calls) != "xx" {
		t.Fatalf("expected exactly one same-session recovery: %s %v", calls, err)
	}
	if _, err := os.Stat(filepath.Join(fixture, "private-stayed-open")); err != nil {
		t.Fatal("endpoint did not remain open while real CLI active", err)
	}
	checkpoints, err := filepath.Glob(filepath.Join(run.sessions, "*", "*", "review", "claude", "unaccepted-receipt-*", "screenshots", "*.png"))
	if err != nil || len(checkpoints) != 7 {
		t.Fatalf("actual screenshots lost after missing MCP receipt: %v %v", checkpoints, err)
	}
}

// Hold the read-only validator while a concurrent defer_review call attempts
// to mutate the task. Only submit_result should win; no dependencies created.
type reviewGateTestCore struct {
	dispatchCore
	arm     atomic.Bool
	entered chan struct{}
	release chan struct{}
}

func (c *reviewGateTestCore) GetCardDetail(ctx context.Context, id int64) (*kanban.CardDetail, error) {
	if c.arm.CompareAndSwap(true, false) {
		close(c.entered)
		select {
		case <-c.release:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	return c.dispatchCore.GetCardDetail(ctx, id)
}
func TestReviewConcurrentSubmitAndDeferralSerializeBusinessOnly(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, dir := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, dir, "feature.txt", "implementation")
	existing := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Missing prerequisite", ColumnID: flow.inbox})
	wrapped := &reviewGateTestCore{dispatchCore: core, entered: make(chan struct{}), release: make(chan struct{})}
	run := dispatchRun{core: wrapped, sessions: t.TempDir(), structuredReceipts: true, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		return dispatchReply{}, nil
	}, host: func(ctx context.Context, _ dispatchProfile, _, _ string, _ bool, s dispatchSession) (dispatchReply, error) {
		if err := dispatchToolForTest(s.reviewURL, "search_cards", map[string]any{"keywords": []string{"Missing"}}); err != nil {
			return dispatchReply{}, err
		}
		kind := "defect"
		r := structuredDispatchReceipt{Version: 2, Outcome: "failed", Summary: "Verified current failure", Evidence: "Actual synthetic evidence", ReturnKind: &kind, Blockers: []kanban.ReworkItem{{ID: "R1-01", Text: "Verified defect"}}}
		wrapped.arm.Store(true)
		submitted := make(chan error, 1)
		go func() { submitted <- dispatchToolForTest(s.reviewURL, "submit_result", r) }()
		select {
		case <-wrapped.entered:
		case <-time.After(time.Second):
			close(wrapped.release)
			return dispatchReply{}, fmt.Errorf("submit validator not reached")
		}
		deferred := make(chan error, 1)
		go func() {
			deferred <- dispatchToolForTest(s.reviewURL, "defer_review", kanban.ReviewDeferral{Reason: "Prerequisite required before checking", Resume: "review", Existing: []int64{existing.ID}})
		}()
		select {
		case err := <-deferred:
			close(wrapped.release)
			return dispatchReply{}, fmt.Errorf("deferral escaped serialized validation: %v", err)
		case <-time.After(100 * time.Millisecond):
		}
		close(wrapped.release)
		if err := <-submitted; err != nil {
			return dispatchReply{}, err
		}
		if err := <-deferred; err == nil {
			return dispatchReply{}, fmt.Errorf("accepted review and deferral both succeeded")
		}
		return dispatchReply{}, nil
	}}
	job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	var block *dispatchBlock
	if err := run.handle(t.Context(), job, &block); err != nil {
		t.Fatal(err)
	}
	got := mustCard(t, core, card.ID)
	if got.ColumnID != flow.dev || len(got.WaitsOn) > 0 || mustCard(t, core, existing.ID).ColumnID != flow.inbox {
		t.Fatalf("deferral side effects escaped: %+v", got.Card)
	}
}

// An actual local result validation can block on its storage dependency. It
// must not pin the observer/host for 90 minutes or turn into another model
// attempt; a late read-only success must never commit the staged response.
type slowValidationCore struct {
	dispatchCore
	arm                        atomic.Bool
	entered, release, finished chan struct{}
}

func (c *slowValidationCore) GetCardDetail(ctx context.Context, id int64) (*kanban.CardDetail, error) {
	if c.arm.CompareAndSwap(true, false) {
		close(c.entered)
		<-c.release
		defer close(c.finished)
	}
	return c.dispatchCore.GetCardDetail(ctx, id)
}

func TestNativeMCPValidationTimeoutDoesNotReplay(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fake CLI")
	}
	fixture := t.TempDir()
	t.Setenv("SLATE_TIMEOUT_FIXTURE", fixture)
	t.Setenv("PATH", fixture+string(os.PathListSeparator)+os.Getenv("PATH"))
	core, human, board, flow := setupMergeTest(t)
	card, dir := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, dir, "feature.txt", "implementation")
	wrapped := &slowValidationCore{dispatchCore: core, entered: make(chan struct{}), release: make(chan struct{}), finished: make(chan struct{})}
	release := sync.OnceFunc(func() { close(wrapped.release) })
	defer release()
	script := `#!/usr/bin/env python3
import sys,os,pathlib,json,urllib.request
p=pathlib.Path(os.environ['SLATE_TIMEOUT_FIXTURE']);argv=sys.argv[1:];sys.stdin.read()
(p/'calls').write_text((p/'calls').read_text()+'x' if (p/'calls').exists() else 'x')
sid=argv[argv.index('--session-id')+1] if '--session-id' in argv else argv[argv.index('--resume')+1]
url=json.loads(argv[argv.index('--mcp-config')+1])['mcpServers']['slate']['url']
r=dict(version=2,outcome='failed',summary='Actual failed before timeout',solution='',evidence='Independent failure',risks='',preview='',task_items=None,blockers=[dict(id='R1-01',text='Actual defect')],replies=None,return_kind='defect',delivery_scope=None,regression=None,screenshots=None,tests=None,decision_replies=None,runtime_screenshot_deferral=None)
req=urllib.request.Request(url,json.dumps(dict(jsonrpc='2.0',id=1,method='tools/call',params=dict(name='submit_result',arguments=r))).encode(),{'Content-Type':'application/json','Accept':'application/json, text/event-stream'})
try:
 data=json.load(urllib.request.urlopen(req,timeout=20));assert data['result']['isError'],data
except Exception:pass
print(json.dumps(dict(type='result',subtype='success',is_error=False,session_id=sid,result=json.dumps(r))),flush=True)
`
	if err := os.WriteFile(filepath.Join(fixture, "claude"), []byte(script), 0700); err != nil {
		t.Fatal(err)
	}
	run := dispatchRun{core: wrapped, sessions: t.TempDir(), structuredReceipts: true, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		return dispatchReply{}, nil
	}, host: func(ctx context.Context, profile dispatchProfile, dir, prompt string, ro bool, s dispatchSession) (dispatchReply, error) {
		wrapped.arm.Store(true)
		return localDispatchHost(ctx, profile, dir, prompt, ro, s)
	}}
	job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var block *dispatchBlock
	start := time.Now()
	err := run.handle(ctx, job, &block)
	select {
	case <-wrapped.entered:
	default:
		t.Fatal("validator not entered")
	}
	release()
	select {
	case <-wrapped.finished:
	case <-time.After(time.Second):
		t.Fatal("late read-only validator did not finish")
	}
	got := mustCard(t, core, card.ID)
	body := lastDesktopComment(got)
	if err == nil || got.ColumnID != flow.review || got.ClaimActive || !strings.Contains(body, "MCP result validation timed out") || strings.Contains(body, "Actual failed before timeout") || time.Since(start) >= 13*time.Second {
		t.Fatalf("timeout re-ran/lost explicit reason: %v col=%d body=%q duration=%s", err, got.ColumnID, body, time.Since(start))
	}
	if calls, err := os.ReadFile(filepath.Join(fixture, "calls")); err != nil || string(calls) != "x" {
		t.Fatalf("unexpected additional model invocation: %s %v", calls, err)
	}
	if block != nil && !block.retryAt.IsZero() {
		t.Fatalf("operational MCP timeout scheduled a model retry: %+v", block)
	}
}

// A defer_review that reached the endpoint but timed out waiting for the
// business gate is still an attempted deferral. A later valid passing receipt
// must not be published, even though no deferral mutation ran.
type slowReviewSearchCore struct {
	dispatchCore
	entered, release chan struct{}
}

func (c *slowReviewSearchCore) PrepareDispatch(ctx context.Context, actor kanban.Actor, card *kanban.CardDetail, in kanban.DispatchPreparation) (*kanban.Card, []kanban.PreparationHit, error) {
	if in.ReviewSearch {
		close(c.entered)
		<-c.release
	}
	return c.dispatchCore.PrepareDispatch(ctx, actor, card, in)
}
func TestReviewDeferralGateTimeoutCannotPass(t *testing.T) {
	core, human, board, flow := setupMergeTest(t)
	card, dir := newMergeTestCard(t, core, human, board, flow)
	mergeTestCommit(t, dir, "feature.txt", "implementation")
	existing := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Missing prerequisite", ColumnID: flow.inbox})
	wrapped := &slowReviewSearchCore{dispatchCore: core, entered: make(chan struct{}), release: make(chan struct{})}
	run := dispatchRun{core: wrapped, sessions: t.TempDir(), structuredReceipts: true, prepareHost: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		return dispatchReply{}, nil
	}, host: func(ctx context.Context, _ dispatchProfile, _, _ string, _ bool, s dispatchSession) (dispatchReply, error) {
		searched := make(chan error, 1)
		go func() {
			searched <- dispatchToolForTest(s.reviewURL, "search_cards", map[string]any{"keywords": []string{"Missing"}})
		}()
		select {
		case <-wrapped.entered:
		case <-time.After(time.Second):
			close(wrapped.release)
			return dispatchReply{}, fmt.Errorf("search gate not entered")
		}
		begin := time.Now()
		deferErr := dispatchToolForTest(s.reviewURL, "defer_review", kanban.ReviewDeferral{Reason: "Missing prerequisites", Resume: "review", Existing: []int64{existing.ID}})
		close(wrapped.release)
		<-searched
		if deferErr == nil || time.Since(begin) > 10*time.Second {
			return dispatchReply{}, fmt.Errorf("defer should time out at business gate: %v elapsed %v", deferErr, time.Since(begin))
		}
		passed := structuredDispatchReceipt{Version: 2, Outcome: "passed", Summary: "Should never be published", Evidence: "Independent fixture check", Regression: []regressionReceipt{{Kind: "file", Path: "feature.txt"}}}
		if err := dispatchToolForTest(s.reviewURL, "submit_result", passed); err != nil {
			return dispatchReply{}, err
		}
		return dispatchReply{}, nil
	}}
	job := dispatchJob{id: card.ID, boardID: board.ID, review: true, engineer: *board.Engineers[2], profile: testDispatchProfile("claude"), flow: flow, project: board.ProjectPath}
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	var block *dispatchBlock
	err := run.handle(ctx, job, &block)
	got := mustCard(t, core, card.ID)
	body := lastDesktopComment(got)
	if !isLocalMCPFault(err) || got.ColumnID != flow.review || got.ClaimActive || !strings.Contains(body, "MCP result validation timed out") || strings.Contains(body, "Should never be published") || len(got.WaitsOn) > 0 || mustCard(t, core, existing.ID).ColumnID != flow.inbox {
		t.Fatalf("failed deferral gate allowed pass: %v col=%d notes=%s", err, got.ColumnID, body)
	}
	if block != nil && !block.retryAt.IsZero() {
		t.Fatal("local gate timeout scheduled another model invocation")
	}
}
