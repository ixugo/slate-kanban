//go:build darwin || linux

package desktop

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// maxKillRounds 是冻结进程树时反复扫描新子进程的最多轮数，防止进程不停派生而死循环。
const maxKillRounds = 10

// configureDispatchProcess 让宿主自成一个进程组，取消时杀掉它的整棵进程树，
// 而不只是宿主本身，这样宿主启动的构建、测试和其他子进程不会变成孤儿。
func configureDispatchProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		killProcessTree(cmd.Process.Pid)
		return nil
	}
}

// killProcessTree 强制结束 pid 及其全部后代进程，包括已经脱离进程组（例如自己 setsid）的后代。
// 先用 SIGSTOP 冻结 pid 和扫描到的后代，再反复扫描直到没有新的后代出现，最后统一 SIGKILL，
// 这样进程来不及派生新的子进程，也不会因父进程先死、子进程被系统接管而丢失追踪。
func killProcessTree(pid int) {
	if pid <= 1 {
		return
	}
	frozen := map[int]bool{pid: true}
	_ = syscall.Kill(pid, syscall.SIGSTOP)
	for range maxKillRounds {
		added := false
		for _, child := range descendantPIDs(pid) {
			if !frozen[child] {
				frozen[child] = true
				added = true
				_ = syscall.Kill(child, syscall.SIGSTOP)
			}
		}
		if !added {
			break
		}
	}
	_ = syscall.Kill(-pid, syscall.SIGKILL)
	for p := range frozen {
		_ = syscall.Kill(p, syscall.SIGKILL)
	}
}

// descendantPIDs 用 ps 列出 pid 当前的全部后代进程号。ps 失败时返回空，调用方按"没有后代"处理。
func descendantPIDs(pid int) []int {
	out, err := exec.Command("ps", "-axo", "pid=,ppid=").Output()
	if err != nil {
		return nil
	}
	children := make(map[int][]int)
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) != 2 {
			continue
		}
		child, err1 := strconv.Atoi(fields[0])
		parent, err2 := strconv.Atoi(fields[1])
		if err1 == nil && err2 == nil {
			children[parent] = append(children[parent], child)
		}
	}
	var all []int
	queue := []int{pid}
	for len(queue) > 0 {
		current := queue[0]
		queue = queue[1:]
		for _, child := range children[current] {
			all = append(all, child)
			queue = append(queue, child)
		}
	}
	return all
}

// processStamp 返回进程的启动时间文本，用来确认进程号仍是当初登记的那个进程；进程不存在时报错。
func processStamp(pid int) (string, error) {
	out, err := exec.Command("ps", "-o", "lstart=", "-p", strconv.Itoa(pid)).Output()
	if err != nil {
		return "", err
	}
	stamp := strings.TrimSpace(string(out))
	if stamp == "" {
		return "", errors.New("process not found")
	}
	return stamp, nil
}

const dispatchChildCleanupSupported = true

// All noninteractive scoped structured runs use this private POSIX session.
// Inherited stdin/stdout/stderr are pipes. Setsid changes neither uid, cwd,
// environment nor the existing cancel/tracker functions. Setsid and Setpgid
// must not both be set: setsid already creates an exclusive process group.
func configureDispatchCompletionProcess(cmd *exec.Cmd) {
	cmd.SysProcAttr.Setpgid = false
	cmd.SysProcAttr.Setsid = true
}

// ESRCH proves that the leader is no longer running. A ps failure, missing
// timestamp, permission denial, or PID reuse is not proof of exit.
func dispatchCompletionLeaderGone(pid int) bool {
	return pid > 1 && errors.Is(unix.Kill(pid, 0), unix.ESRCH)
}

// A separate session prevents a different session from joining this group.
// Still require an identity anchor before adopting any member, and recheck
// individual PID, creation stamp, PGID and SID immediately before signaling.
func dispatchCompletionChildren(pid int, stamp string, known []trackedProcess) []trackedProcess {
	if pid <= 1 || stamp == "" {
		return known
	}
	out, err := exec.Command("ps", "-axo", "pid=,pgid=,stat=,lstart=").Output()
	if err != nil {
		return known
	}
	members := map[int]trackedProcess{}
	live := map[int]bool{}
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		id, e1 := strconv.Atoi(fields[0])
		g, e2 := strconv.Atoi(fields[1])
		if e1 != nil || e2 != nil || g != pid || id <= 1 {
			continue
		}
		if sid, err := unix.Getsid(id); err != nil || sid != pid {
			continue
		}
		members[id] = trackedProcess{PID: id, Stamp: strings.Join(fields[3:], " ")}
		live[id] = !strings.HasPrefix(fields[2], "Z")
	}
	root := trackedProcess{PID: pid, Stamp: strings.Join(strings.Fields(stamp), " ")}
	// The leader may have already exited while children retain the session.
	// Preserve only known identities until ownership is anchored by a matching
	// living member; never adopt a newly reused PGID/SID on its numeric ID alone.
	anchored := members[pid] == root && live[pid] && dispatchCompletionMember(pid, root)
	var retained []trackedProcess
	if !anchored {
		for _, child := range known {
			if members[child.PID] == child && live[child.PID] && dispatchCompletionMember(pid, child) {
				retained = append(retained, child)
				anchored = true
			}
		}
	}
	if !anchored {
		return retained
	}
	var result []trackedProcess
	for id, child := range members {
		if id != pid && live[id] {
			result = append(result, child)
		}
	}
	return result
}

func dispatchCompletionMember(group int, process trackedProcess) bool {
	if process.PID <= 1 || process.Stamp == "" {
		return false
	}
	if pgid, err := syscall.Getpgid(process.PID); err != nil || pgid != group {
		return false
	}
	if sid, err := unix.Getsid(process.PID); err != nil || sid != group {
		return false
	}
	stamp, err := processStamp(process.PID)
	return err == nil && strings.Join(strings.Fields(stamp), " ") == strings.Join(strings.Fields(process.Stamp), " ")
}

// Never SIGSTOP any child during a confirmed native completion. POSIX can
// send SIGHUP + SIGCONT to every member (including the live CLI) when a
// stopped process group becomes orphaned. Signal only individually verified
// children directly; recheck the exclusive session for concurrently forked
// descendants for a bounded number of rounds. The leader is never included.
func stopDispatchCompletionChildren(group int, stamp string, children []trackedProcess) int {
	sent := map[trackedProcess]bool{}
	// Keep the last confirmed members as anchors until they disappear; while
	// the leader is alive a newly reparented member remains in our private
	// session and group and can be safely observed on the next snapshot.
	for round := 0; round < maxKillRounds; round++ {
		children = dispatchCompletionChildren(group, stamp, children)
		if len(children) == 0 {
			break
		}
		for _, child := range children {
			if child.PID == group || sent[child] || !dispatchCompletionMember(group, child) {
				continue
			}
			if syscall.Kill(child.PID, syscall.SIGKILL) == nil {
				sent[child] = true
			}
		}
		// Give the kernel time to deliver SIGKILL and reparent the dying process's
		// descendants before the next bounded snapshot. No stopped processes.
		time.Sleep(20 * time.Millisecond)
	}
	return len(sent)
}
