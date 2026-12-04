//go:build !linux && !darwin

package kanban

import "os/exec"

// CommandContext terminates the process itself on the remaining platforms.
func configureScheduleProcess(_ *exec.Cmd) {}
