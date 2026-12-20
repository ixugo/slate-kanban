package desktop

import (
	"sync/atomic"
	"testing"
	"time"

	"slate-kanban/internal/core/kanban"
)

// TestDispatchPulse 验证实际空闲调度会续报，读取本身不续期，停止后可以区分暂停及失联。
func TestDispatchPulse(t *testing.T) {
	var clock atomic.Int64
	clock.Store(time.Now().Unix())
	core, _, b, _ := newDispatchTestBoard(t, kanban.WithClock(func() time.Time { return time.Unix(clock.Load(), 0) }))
	// 读取最新状态，确认查询本身不改变观测时间。
	status := func() *kanban.DispatchReport {
		r, err := core.DispatchStatus(t.Context(), b.ID)
		if err != nil {
			t.Fatal(err)
		}
		return r
	}
	if status().Desktop != "unknown" {
		t.Fatal("不应推断在线")
	}
	stop := startDispatchFixture(t, core, b, nil)
	waitDesktopCheck(t, func() bool { return status().Desktop == "online" })
	stop()
	clock.Add(120)
	if status().Desktop != "expired" {
		t.Fatal("心跳应过期")
	}
	core.PauseDesktop(true)
	if status().Desktop != "paused" {
		t.Fatal("未标记暂停")
	}
}
