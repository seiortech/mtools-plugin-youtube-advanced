//go:build !windows

package engine

import (
	"os/exec"
	"syscall"
)

// PrepareCommand sets up a new process group for the subprocess so all child
// processes (e.g. yt-dlp, ffmpeg) can be terminated together on cancellation.
func PrepareCommand(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error {
		if cmd.Process == nil {
			return nil
		}
		return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL)
	}
}

func prepareCommand(cmd *exec.Cmd) {
	PrepareCommand(cmd)
}
