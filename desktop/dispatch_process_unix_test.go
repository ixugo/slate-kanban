//go:build darwin || linux

package desktop

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"
)

// processGone 判断进程号对应的进程是否已经不存在（僵尸进程也算已经结束）。
func processGone(pid int) bool {
	if err := syscall.Kill(pid, 0); errors.Is(err, syscall.ESRCH) {
		return true
	}
	out, err := exec.Command("ps", "-o", "stat=", "-p", strconv.Itoa(pid)).Output()
	return err != nil || strings.HasPrefix(strings.TrimSpace(string(out)), "Z")
}

// waitProcessesGone 等待全部进程号结束，超时则失败。
func waitProcessesGone(t *testing.T, pids ...int) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for _, pid := range pids {
		for !processGone(pid) {
			if time.Now().After(deadline) {
				t.Fatalf("process %d is still running", pid)
			}
			time.Sleep(20 * time.Millisecond)
		}
	}
}

// readPIDFile 等待脚本写出进程号文件并读出，超时则失败。
func readPIDFile(t *testing.T, file string) int {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if raw, err := os.ReadFile(file); err == nil {
			if pid, err := strconv.Atoi(strings.TrimSpace(string(raw))); err == nil {
				return pid
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("pid file %s was not written", file)
	return 0
}

// escapingTree 启动一棵进程树：根进程 sh 派生一个普通后台子进程，
// 和一个用 python 调 setsid 脱离了进程组的孙进程。返回根、子、孙三个进程号。
func escapingTree(t *testing.T, dir string) (root *exec.Cmd, pids [3]int) {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is required to create a process that leaves its process group")
	}
	script := `sleep 300 &
echo $! > "$1/child.pid"
python3 -c 'import os,sys,time
os.setsid()
open(sys.argv[1]+"/escaped.pid","w").write(str(os.getpid()))
time.sleep(300)' "$1" &
wait
`
	root = exec.Command("sh", "-c", script, "sh", dir)
	root.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := root.Start(); err != nil {
		t.Fatal(err)
	}
	// 测试失败提前退出时兜底杀树；回收（Wait）由各个用例自己负责，避免重复 Wait。
	t.Cleanup(func() { killProcessTree(root.Process.Pid) })
	return root, [3]int{root.Process.Pid, readPIDFile(t, filepath.Join(dir, "child.pid")), readPIDFile(t, filepath.Join(dir, "escaped.pid"))}
}

// killProcessTree 必须连脱离进程组的孙进程一起杀掉，否则它们会变成孤儿。
func TestKillProcessTreeKillsDescendantsThatLeftTheProcessGroup(t *testing.T) {
	root, pids := escapingTree(t, t.TempDir())
	go func() { _ = root.Wait() }()
	if pgid, err := syscall.Getpgid(pids[2]); err != nil || pgid == pids[0] {
		t.Fatalf("fixture error: the grandchild must be outside the root's process group (pgid %d, err %v)", pgid, err)
	}
	killProcessTree(pids[0])
	waitProcessesGone(t, pids[:]...)
}

// 经 localDispatchHost 启动的宿主在 context 取消（应用退出、停用派发）时，
// 它的整棵进程树都要被强制结束，进程名单也要清空。
func TestLocalDispatchHostCancelKillsWholeProcessTree(t *testing.T) {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("python3 is required to create a process that leaves its process group")
	}
	bin, work := t.TempDir(), t.TempDir()
	t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	script := `#!/bin/sh
cat > /dev/null
sleep 300 &
echo $! > "` + work + `/child.pid"
python3 -c 'import os,sys,time
os.setsid()
open(sys.argv[1]+"/escaped.pid","w").write(str(os.getpid()))
time.sleep(300)' "` + work + `" &
wait
`
	if err := os.WriteFile(filepath.Join(bin, "claude"), []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	tracker := newHostTracker(filepath.Join(work, "hosts.json"))
	ctx, cancel := context.WithCancel(withHostTracker(t.Context(), tracker))
	defer cancel()
	done := make(chan error, 1)
	go func() {
		_, err := localDispatchHost(ctx, testDispatchProfile("claude"), work, "prompt", true, dispatchSession{})
		done <- err
	}()
	child, escaped := readPIDFile(t, filepath.Join(work, "child.pid")), readPIDFile(t, filepath.Join(work, "escaped.pid"))
	// Child PID files can be written before the parent finishes registering
	// the host (processStamp and the atomic persistence happen after Start).
	// Wait for the actual registration, while still requiring it to happen
	// and verifying complete process-tree cleanup below.
	deadline := time.Now().Add(5 * time.Second)
	for {
		tracker.mu.Lock()
		tracked := len(tracker.live)
		tracker.mu.Unlock()
		if tracked == 1 {
			break
		}
		if tracked > 1 || time.Now().After(deadline) {
			t.Fatalf("the running host must be tracked, got %d", tracked)
		}
		select {
		case err := <-done:
			t.Fatalf("host exited before it was tracked: %v", err)
		case <-time.After(20 * time.Millisecond):
		}
	}
	cancel()
	select {
	case err := <-done:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("want context.Canceled, got %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("the host did not stop after cancellation")
	}
	waitProcessesGone(t, child, escaped)
	tracker.mu.Lock()
	defer tracker.mu.Unlock()
	if len(tracker.live) != 0 {
		t.Fatalf("a finished host must be removed from the list, got %v", tracker.live)
	}
}

// killAll 是退出前的兜底：名单里仍存活的进程树被全部杀掉，名单清空。
func TestHostTrackerKillAllKillsRegisteredProcessTrees(t *testing.T) {
	dir := t.TempDir()
	root, pids := escapingTree(t, dir)
	go func() { _ = root.Wait() }()
	tracker := newHostTracker(filepath.Join(dir, "hosts.json"))
	tracker.add(pids[0])
	tracker.killAll()
	waitProcessesGone(t, pids[:]...)
	if raw, err := os.ReadFile(filepath.Join(dir, "hosts.json")); err != nil || strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("the list must be empty after killAll: %q %v", raw, err)
	}
}

// 应用被强杀或崩溃后，下次启动要清掉上次遗留的孤儿宿主；
// 但进程号被系统复用给无关进程时（启动时间对不上）绝不能误杀。
func TestHostTrackerSweepsStaleProcessesButNotReusedPIDs(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "hosts.json")
	orphan := exec.Command("sleep", "300")
	bystander := exec.Command("sleep", "300")
	for _, cmd := range []*exec.Cmd{orphan, bystander} {
		if err := cmd.Start(); err != nil {
			t.Fatal(err)
		}
		go func() { _ = cmd.Wait() }()
		t.Cleanup(func() { _ = cmd.Process.Kill() })
	}
	previous := newHostTracker(file)
	previous.add(orphan.Process.Pid)
	previous.add(bystander.Process.Pid)
	previous.mu.Lock()
	reused := previous.live[bystander.Process.Pid]
	reused.Stamp = "Mon Jan  1 00:00:00 2001" // 进程号相同但启动时间不同，模拟进程号被复用
	previous.live[bystander.Process.Pid] = reused
	previous.saveLocked()
	previous.mu.Unlock()
	// 此时的"上次运行"已经消失，只剩磁盘上的名单；新的登记器在启动时清扫。
	newHostTracker(file).sweepStale()
	waitProcessesGone(t, orphan.Process.Pid)
	if processGone(bystander.Process.Pid) {
		t.Fatal("a process whose start time does not match the list must not be killed")
	}
	if raw, err := os.ReadFile(file); err != nil || strings.TrimSpace(string(raw)) != "[]" {
		t.Fatalf("the list must be cleared after the sweep: %q %v", raw, err)
	}
}

// 名单损坏或缺失时，清扫什么都不做，也不报错。
func TestHostTrackerSweepIgnoresMissingOrBrokenList(t *testing.T) {
	dir := t.TempDir()
	newHostTracker(filepath.Join(dir, "missing.json")).sweepStale()
	broken := filepath.Join(dir, "broken.json")
	if err := os.WriteFile(broken, []byte("not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	newHostTracker(broken).sweepStale()
	newHostTracker("").sweepStale()
	var nilTracker *hostTracker
	nilTracker.sweepStale()
	nilTracker.killAll()
	nilTracker.add(1)()
}
