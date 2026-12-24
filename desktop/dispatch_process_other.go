//go:build !darwin && !linux

package desktop

import (
	"errors"
	"os/exec"
	"strconv"
)

// configureDispatchProcess 让取消时杀掉宿主的整棵进程树。
func configureDispatchProcess(cmd *exec.Cmd) {
	cmd.Cancel = func() error {
		killProcessTree(cmd.Process.Pid)
		return nil
	}
}

// killProcessTree 用 taskkill 强制结束 pid 及其全部后代进程。
func killProcessTree(pid int) {
	if pid <= 4 {
		return
	}
	_ = exec.Command("taskkill", "/T", "/F", "/PID", strconv.Itoa(pid)).Run()
}

// processStamp 在本平台不可用，登记的进程不会在下次启动时被清扫（正常退出仍会被杀掉）。
func processStamp(int) (string, error) {
	return "", errors.New("process stamp is not supported on this platform")
}

// This recovery is only enabled when the OS supports verifiable private
// process group membership. Retain existing behavior on other platforms.
const dispatchChildCleanupSupported = false

func dispatchCompletionChildren(_ int, _ string, known []trackedProcess) []trackedProcess {
	return known
}
func stopDispatchCompletionChildren(int, string, []trackedProcess) int { return 0 }

func configureDispatchCompletionProcess(*exec.Cmd) {}
func dispatchCompletionLeaderGone(int) bool        { return false }
