package desktop

import (
	"context"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"sync"
)

// trackedProcess 是登记在册的一个宿主进程。stamp 是进程的启动时间标识，
// 用来在进程号被系统复用时分辨"还是当初那个进程"，避免误杀无关进程。
type trackedProcess struct {
	PID   int    `json:"pid"`
	Stamp string `json:"stamp"`
}

// hostTracker 登记桌面端启动的所有宿主进程，并把名单落盘。
// 正常退出时它兜底杀掉仍在运行的宿主；应用被强杀或崩溃后，下次启动时按落盘的名单清扫孤儿进程。
type hostTracker struct {
	file string
	mu   sync.Mutex
	live map[int]trackedProcess
}

// trackerKey 是把 hostTracker 放进 context 的键。
type trackerKey struct{}

// newHostTracker 创建登记器，名单保存在 file。
func newHostTracker(file string) *hostTracker {
	return &hostTracker{file: file, live: make(map[int]trackedProcess)}
}

// withHostTracker 返回携带登记器的 context，localDispatchHost 启动宿主时据此登记。
func withHostTracker(ctx context.Context, t *hostTracker) context.Context {
	return context.WithValue(ctx, trackerKey{}, t)
}

// hostTrackerFrom 取出 context 里的登记器，没有时返回 nil（所有方法对 nil 都是空操作）。
func hostTrackerFrom(ctx context.Context) *hostTracker {
	t, _ := ctx.Value(trackerKey{}).(*hostTracker)
	return t
}

// add 登记一个刚启动的进程并落盘，返回在进程结束后调用的注销函数。
func (t *hostTracker) add(pid int) func() {
	if t == nil {
		return func() {}
	}
	stamp, _ := processStamp(pid)
	t.mu.Lock()
	t.live[pid] = trackedProcess{PID: pid, Stamp: stamp}
	t.saveLocked()
	t.mu.Unlock()
	return func() {
		t.mu.Lock()
		delete(t.live, pid)
		t.saveLocked()
		t.mu.Unlock()
	}
}

// saveLocked 把当前名单原子写入磁盘；调用方必须持有 t.mu。写失败只记日志，不影响派发。
func (t *hostTracker) saveLocked() {
	if t.file == "" {
		return
	}
	entries := make([]trackedProcess, 0, len(t.live))
	for entry := range maps.Values(t.live) {
		entries = append(entries, entry)
	}
	raw, err := json.Marshal(entries)
	if err != nil {
		return
	}
	tmp, err := os.CreateTemp(filepath.Dir(t.file), ".dispatch-hosts-")
	if err != nil {
		slog.Warn("无法保存桌面派发的宿主进程名单", "err", err)
		return
	}
	defer os.Remove(tmp.Name())
	_, err = tmp.Write(raw)
	if err = errors.Join(err, tmp.Close(), os.Rename(tmp.Name(), t.file)); err != nil {
		slog.Warn("无法保存桌面派发的宿主进程名单", "err", err)
	}
}

// killAll 强制结束名单里仍在运行的全部宿主进程树，并清空名单。
// 正常情况下取消 context 已经杀掉了它们，这里是退出前的兜底。
func (t *hostTracker) killAll() {
	if t == nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	for pid := range t.live {
		killProcessTree(pid)
	}
	clear(t.live)
	t.saveLocked()
}

// sweepStale 清扫上次运行遗留的孤儿宿主：读出落盘的名单，只杀"进程号和启动时间都对得上"的进程，
// 然后清空名单。名单缺失或损坏时什么都不杀。
func (t *hostTracker) sweepStale() {
	if t == nil || t.file == "" {
		return
	}
	raw, err := os.ReadFile(t.file)
	if err != nil {
		return
	}
	var entries []trackedProcess
	if json.Unmarshal(raw, &entries) != nil {
		return
	}
	for _, entry := range entries {
		if entry.PID <= 1 || entry.Stamp == "" {
			continue
		}
		if stamp, err := processStamp(entry.PID); err == nil && stamp == entry.Stamp {
			slog.Warn("清理上次运行遗留的宿主进程", "pid", entry.PID)
			killProcessTree(entry.PID)
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.saveLocked()
}
