//go:build windows

package igtools

import (
	"os/exec"
	"strings"
	"syscall"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/procbox"
)

func setProcAttrs(cmd *exec.Cmd, sh ShellSpec, command string) {
	a := &syscall.SysProcAttr{HideWindow: true, CreationFlags: createNoWindow}
	if sh.Verbatim {
		// windowsVerbatimArguments：命令行原样拼接
		a.CmdLine = syscallEscape(sh.File) + " " + strings.Join(sh.Args(command), " ")
	}
	cmd.SysProcAttr = a
}

func syscallEscape(s string) string { return syscall.EscapeArg(s) }

func startShellCmd(cmd *exec.Cmd) (*procbox.Box, error) {
	box := procbox.New(procbox.Config{Profile: procbox.ProfileCLI})
	if err := box.Start(cmd); err != nil {
		_ = box.Close()
		return nil, err
	}
	return box, nil
}

func waitShellCmd(box *procbox.Box, cmd *exec.Cmd) error {
	if box != nil {
		return box.Wait()
	}
	return cmd.Wait()
}

func closeShellBox(box *procbox.Box) {
	if box != nil {
		_ = box.Close()
	}
}

// killTree（Windows：Job Object TerminateJobObject 原子强杀进程树）
func killTree(box *procbox.Box, cmd *exec.Cmd) {
	if box != nil {
		if err := box.Terminate(); err == nil {
			return
		}
	}
	if cmd.Process != nil {
		_ = cmd.Process.Kill()
	}
}

func exitSignal(syscall.WaitStatus) string { return "" }

// CREATE_NO_WINDOW：不给控制台子进程建控制台窗口（只设 HideWindow 时，
// 默认终端是 Windows Terminal 的机器上仍会弹出窗口）
const createNoWindow = 0x08000000
