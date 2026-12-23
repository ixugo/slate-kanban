//go:build darwin || linux

package desktop

import (
	"errors"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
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

// Snapshot only descendants that are members of this invocation's private
// process group. If the original leader is gone, previously verified live
// children can still anchor the snapshot; never adopt arbitrary group members.
func dispatchCompletionChildren(pid int, stamp string, known []trackedProcess) []trackedProcess {
	if pid <= 1 || stamp == "" {
		return known
	}
	// One process-table snapshot records ancestry, membership and start time.
	// This also keeps the once-per-second monitor inexpensive for many agents.
	out, err := exec.Command("ps", "-axo", "pid=,ppid=,pgid=,lstart=").Output()
	if err != nil {
		return known
	}
	type entry struct {
		group   int
		process trackedProcess
	}
	entries := map[int]entry{}
	children := map[int][]int{}
	for line := range strings.SplitSeq(string(out), "\n") {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		id, e1 := strconv.Atoi(fields[0])
		parent, e2 := strconv.Atoi(fields[1])
		g, e3 := strconv.Atoi(fields[2])
		if e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		e := entry{group: g, process: trackedProcess{PID: id, Stamp: strings.Join(fields[3:], " ")}}
		entries[id] = e
		children[parent] = append(children[parent], id)
	}
	root, ok := entries[pid]
	var result []trackedProcess
	var queue []int
	seen := map[int]bool{pid: true}
	if ok && root.group == pid && root.process.Stamp == strings.Join(strings.Fields(stamp), " ") {
		queue = append(queue, pid)
	}
	// A known child can be reparented before its parent's CLI exits. Keep its
	// exact identity only while the current table still confirms its group
	// and creation time, and follow descendants of that known anchor.
	for _, child := range known {
		if cur, ok := entries[child.PID]; ok && cur.group == pid && cur.process.Stamp == child.Stamp && !seen[child.PID] {
			seen[child.PID] = true
			result = append(result, cur.process)
			queue = append(queue, child.PID)
		}
	}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		for _, child := range children[cur] {
			if seen[child] || child <= 1 {
				continue
			}
			seen[child] = true
			queue = append(queue, child)
			if e := entries[child]; e.group == pid {
				result = append(result, e.process)
			}
		}
	}
	return result
}

func ownedDispatchCompletionChild(group int, child trackedProcess) bool {
	if child.PID <= 1 || child.PID == group || child.Stamp == "" {
		return false
	}
	if pgid, err := syscall.Getpgid(child.PID); err != nil || pgid != group {
		return false
	}
	stamp, err := processStamp(child.PID)
	return err == nil && strings.Join(strings.Fields(stamp), " ") == strings.Join(strings.Fields(child.Stamp), " ")
}

// Freeze each identified child before repeating the ancestry snapshot so a
// racing descendant cannot fork indefinitely while its parent is cleaned up.
// Never signal an unknown group or a process whose start identity changed.
func stopDispatchCompletionChildren(group int, stamp string, children []trackedProcess) int {
	frozen := map[int]trackedProcess{}
	for range maxKillRounds {
		added := false
		for _, child := range children {
			if _, ok := frozen[child.PID]; ok || !ownedDispatchCompletionChild(group, child) {
				continue
			}
			if syscall.Kill(child.PID, syscall.SIGSTOP) == nil {
				frozen[child.PID] = child
				added = true
			}
		}
		if !added {
			break
		}
		children = dispatchCompletionChildren(group, stamp, children)
	}
	n := 0
	for _, child := range frozen {
		if ownedDispatchCompletionChild(group, child) && syscall.Kill(child.PID, syscall.SIGKILL) == nil {
			n++
		}
	}
	return n
}

func freezeDispatchCompletionLeader(cmd *exec.Cmd) {
	// os.Process is the original child handle, not a newly looked-up PID.
	_ = cmd.Process.Signal(syscall.SIGSTOP)
}
