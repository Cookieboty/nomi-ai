//go:build !windows

package igtools

import (
	"os/exec"
	"syscall"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/procbox"
	"golang.org/x/sys/unix"
)

func setProcAttrs(cmd *exec.Cmd, _ ShellSpec, _ string) {
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
}

func startShellCmd(cmd *exec.Cmd) (*procbox.Box, error) {
	return nil, cmd.Start()
}

func waitShellCmd(_ *procbox.Box, cmd *exec.Cmd) error {
	return cmd.Wait()
}

func closeShellBox(*procbox.Box) {}

func killTree(_ *procbox.Box, cmd *exec.Cmd) {
	if cmd.Process == nil {
		return
	}
	if err := syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL); err != nil {
		_ = cmd.Process.Kill()
	}
}

func exitSignal(st syscall.WaitStatus) string {
	if !st.Signaled() {
		return ""
	}
	return unix.SignalName(st.Signal())
}
