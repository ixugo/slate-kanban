package desktop

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

// dispatchRetryTestDelay 是测试里两次自动放行的间隔，远短于正式的 5 分钟。
const dispatchRetryTestDelay = 100 * time.Millisecond

// startRetryFixture 启动一位研发，宿主在正式执行阶段按 formal 的返回处理；
// 返回该任务被派发的次数计数器。刷新间隔调小，让到点的自动放行不必干等 10 秒。
func startRetryFixture(t *testing.T, core kanban.Core, board *kanban.BoardDetail, cardID int64, delays []time.Duration, formal func(call int32) (dispatchReply, error)) *atomic.Int32 {
	t.Helper()
	dispatched, formalCalls := new(atomic.Int32), new(atomic.Int32)
	run := dispatchRun{
		core:     core,
		config:   dispatchConfig{Profiles: testDispatchProfiles(map[int64]string{board.Engineers[0].ID: "codex"})},
		sessions: t.TempDir(), installed: testInstalledHosts,
		refreshEvery: 20 * time.Millisecond, retryDelays: delays,
		update: func(_ int64, status engineerStatus) {
			if status.State == "working" && status.CardID == cardID {
				dispatched.Add(1)
			}
		},
		host: func(ctx context.Context, _ dispatchProfile, _, prompt string, readOnly bool, _ dispatchSession) (dispatchReply, error) {
			switch {
			case strings.Contains(prompt, "Outcome must be keywords."):
				return dispatchReply{Outcome: "keywords", Summary: "[]"}, nil
			case readOnly:
				return dispatchReply{Outcome: "plan", Summary: "Plan"}, nil
			}
			return formal(formalCalls.Add(1))
		},
	}
	startDispatchRunFixture(t, &run)
	return dispatched
}

// waitDispatchCount 等任务被派发到指定次数。
func waitDispatchCount(t *testing.T, dispatched *atomic.Int32, want int32) {
	t.Helper()
	waitDesktopCheck(t, func() bool { return dispatched.Load() >= want })
}

// assertDispatchCountStays 确认在 wait 时间内任务不再被派发。
func assertDispatchCountStays(t *testing.T, dispatched *atomic.Int32, want int32, wait time.Duration) {
	t.Helper()
	time.Sleep(wait)
	if got := dispatched.Load(); got != want {
		t.Fatalf("card was dispatched %d times, want it to stay at %d", got, want)
	}
}

// TestDesktopDispatchHostFailureRetriesAutomatically 复现任务因网络中断等宿主进程故障被永久屏蔽：
// 第一次派发里宿主连续崩溃，故障任务到点后必须自动重新派发，恢复后正常交给审查，不能等人来动它。
func TestDesktopDispatchHostFailureRetriesAutomatically(t *testing.T) {
	ctx := t.Context()
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Network outage", ColumnID: flow.dev})
	// 一次派发里宿主最多跑 1+dispatchUnconfirmedRetries 次正式执行，前面几次都崩溃，之后恢复。
	dispatched := startRetryFixture(t, core, board, card.ID, []time.Duration{dispatchRetryTestDelay}, func(call int32) (dispatchReply, error) {
		if call <= 1+dispatchUnconfirmedRetries {
			return dispatchReply{}, errHostCrashed
		}
		return dispatchReply{Outcome: outcomeReported, Summary: "Report", Items: "- [x] Report"}, nil
	})
	waitDispatchCount(t, dispatched, 2)
	waitDesktopCheck(t, func() bool {
		got, err := core.GetCardDetail(ctx, card.ID)
		return err == nil && got.ColumnID == flow.review && !got.ClaimActive
	})
}

// TestDesktopDispatchHostFailureRetriesAreBounded 验证自动放行次数有上限，用完后仍等人改动，
// 人评论之后重新计数；宿主跑完但内容不合格的故障不自动放行。
func TestDesktopDispatchHostFailureRetriesAreBounded(t *testing.T) {
	delays := []time.Duration{dispatchRetryTestDelay, dispatchRetryTestDelay}
	t.Run("host crash stops after the delays are used", func(t *testing.T) {
		ctx := t.Context()
		core, human, board, flow := newDispatchTestBoard(t)
		card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Persistent outage", ColumnID: flow.dev})
		dispatched := startRetryFixture(t, core, board, card.ID, delays, func(int32) (dispatchReply, error) {
			return dispatchReply{}, errHostCrashed
		})
		// 首次派发加两次自动放行，一共三次。
		waitDispatchCount(t, dispatched, int32(1+len(delays)))
		assertDispatchCountStays(t, dispatched, int32(1+len(delays)), 20*dispatchRetryTestDelay)
		if _, err := core.AddComment(ctx, human, card.ID, "Please try again."); err != nil {
			t.Fatal(err)
		}
		// 人的新评论解除屏蔽并重新计数：这次派发后又有两次自动放行，然后再次停住。
		total := int32(2 * (1 + len(delays)))
		waitDispatchCount(t, dispatched, total)
		assertDispatchCountStays(t, dispatched, total, 20*dispatchRetryTestDelay)
	})
	t.Run("unconfirmed content is not retried", func(t *testing.T) {
		core, human, board, flow := newDispatchTestBoard(t)
		card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Bad receipt", ColumnID: flow.dev})
		dispatched := startRetryFixture(t, core, board, card.ID, delays, func(int32) (dispatchReply, error) {
			return dispatchReply{}, errors.Join(errUnconfirmedRun, errors.New("receipt was malformed"))
		})
		waitDispatchCount(t, dispatched, 1)
		assertDispatchCountStays(t, dispatched, 1, 20*dispatchRetryTestDelay)
	})
}

// TestDispatchScheduleHostRetry 验证排期只针对宿主进程故障，次数用完不再排期，并能带到工程师状态里。
func TestDispatchScheduleHostRetry(t *testing.T) {
	short := []time.Duration{time.Minute, 2 * time.Minute}
	for _, tc := range []struct {
		name      string
		run       dispatchRun
		cause     error
		used      int
		wantDelay time.Duration
	}{
		{"first host crash", dispatchRun{retryDelays: short}, errHostCrashed, 0, time.Minute},
		{"second host crash", dispatchRun{retryDelays: short}, errHostCrashed, 1, 2 * time.Minute},
		{"delays used up", dispatchRun{retryDelays: short}, errHostCrashed, 2, 0},
		{"content problem", dispatchRun{retryDelays: short}, errUnconfirmedRun, 0, 0},
		{"default delays", dispatchRun{}, errHostCrashed, 0, dispatchBackoff[0]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			block := &dispatchBlock{version: 3, seq: 9}
			before := time.Now()
			tc.run.scheduleHostRetry(block, tc.cause, tc.used)
			if tc.wantDelay == 0 {
				if !block.retryAt.IsZero() || block.retries != 0 {
					t.Fatalf("block must stay unscheduled, got %+v", block)
				}
				return
			}
			if got := block.retryAt.Sub(before); got < tc.wantDelay || got > tc.wantDelay+time.Minute/2 || block.retries != tc.used+1 {
				t.Fatalf("retry scheduled after %s with %d retries, want %s and %d", got, block.retries, tc.wantDelay, tc.used+1)
			}
			if status := (dispatchJob{id: 5}).blockedStatus(block); status.State != "blocked" || !status.Retry.Equal(block.retryAt) {
				t.Fatalf("blocked status does not carry the retry time: %+v", status)
			}
		})
	}
	run := dispatchRun{}
	run.scheduleHostRetry(nil, errHostCrashed, 0)
	if status := (dispatchJob{id: 5}).blockedStatus(nil); !status.Retry.IsZero() {
		t.Fatalf("status without a block must not carry a retry time: %+v", status)
	}
}

// TestLocalDispatchHostMarksProcessFailure 用隔离的 codex 可执行程序验证：
// 进程异常退出或没留下回执才带"宿主进程故障"标记；进程正常结束但回执格式不合格不带。
func TestLocalDispatchHostMarksProcessFailure(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("executable fixtures are POSIX shell scripts")
	}
	bin := t.TempDir()
	t.Setenv("HOME", bin)
	t.Setenv("PATH", bin+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	writeReceipt := func(content string) string {
		return `#!/bin/sh
while [ "$#" -gt 0 ]; do
  if [ "$1" = "--output-last-message" ]; then
    printf '%s' '` + content + `' > "$2"
    exit 0
  fi
  shift
done
exit 1
`
	}
	for _, tc := range []struct {
		name, script string
		wantCrashed  bool
	}{
		{"exits with an error", "#!/bin/sh\nexit 1\n", true},
		{"leaves no receipt", "#!/bin/sh\nexit 0\n", true},
		{"malformed receipt", writeReceipt("not json"), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := os.WriteFile(filepath.Join(bin, "codex"), []byte(tc.script), 0o700); err != nil {
				t.Fatal(err)
			}
			_, err := localDispatchHost(t.Context(), testDispatchProfile("codex"), bin, "prompt", true, dispatchSession{})
			if !errors.Is(err, errUnconfirmedRun) || errors.Is(err, errHostRunFailed) != tc.wantCrashed {
				t.Fatalf("got %v, want an unconfirmed run with process failure marked as %t", err, tc.wantCrashed)
			}
		})
	}
}

func TestConnectivityFailureDoesNotImmediatelyOpenAnotherHost(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t)
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Connection unavailable", ColumnID: flow.dev})
	var calls atomic.Int32
	dispatched := startRetryFixture(t, core, board, card.ID, []time.Duration{time.Hour}, func(int32) (dispatchReply, error) {
		calls.Add(1)
		return dispatchReply{}, errHostConnectivity
	})
	waitDispatchCount(t, dispatched, 1)
	waitDesktopCheck(t, func() bool {
		detail, err := core.GetCardDetail(t.Context(), card.ID)
		return calls.Load() > 0 && err == nil && !detail.ClaimActive
	})
	assertDispatchCountStays(t, dispatched, 1, 300*time.Millisecond)
	if got := calls.Load(); got != 1 {
		t.Fatalf("connection failure opened %d formal runs, want 1", got)
	}
}

func TestAdvisoryConnectivityFailureDoesNotSkipFormalAttempt(t *testing.T) {
	core, human, board, flow := newDispatchTestBoard(t)
	createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Related", ColumnID: flow.done})
	card := createContextCard(t, core, human, board.ID, kanban.CreateCardInput{Title: "Connection unavailable", ColumnID: flow.todo})
	calls := 0
	run := dispatchRun{core: core, sessions: t.TempDir(), host: func(context.Context, dispatchProfile, string, string, bool, dispatchSession) (dispatchReply, error) {
		calls++
		return dispatchReply{}, errHostConnectivity
	}}
	job := dispatchJob{id: card.ID, engineer: *board.Engineers[0], profile: testDispatchProfile("codex"), flow: flow, project: board.ProjectPath}
	var block *dispatchBlock
	err := run.handle(t.Context(), job, &block)
	if !errors.Is(err, errHostConnectivity) || calls != 2 || block == nil || block.retryAt.IsZero() {
		t.Fatalf("expected one advisory and one formal call before delayed retry, calls=%d err=%v block=%+v", calls, err, block)
	}
}

func TestLocalHostConnectivityFailureBeforeSession(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	dir := t.TempDir()
	t.Setenv("PATH", dir+string(os.PathListSeparator)+"/usr/bin"+string(os.PathListSeparator)+"/bin")
	if err := os.WriteFile(filepath.Join(dir, "codex"), []byte("#!/bin/sh\nprintf '%s\\n' 'workspace routing discovery timed out' >&2\nexit 1\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	_, err := localDispatchHost(t.Context(), testDispatchProfile("codex"), dir, "prompt", false, dispatchSession{dir: t.TempDir()})
	if !errors.Is(err, errHostConnectivity) || !errors.Is(err, errHostNoSession) || !errors.Is(err, errHostRunFailed) {
		t.Fatalf("expected failure without resumable session, got %v", err)
	}
}
