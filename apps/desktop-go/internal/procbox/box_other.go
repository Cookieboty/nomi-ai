//go:build !windows

package procbox

import (
	"errors"
	"os/exec"
)

type platformState struct {
	cmd *exec.Cmd
}

// Start 在非 Windows 平台直接启动子进程（平台级 FS/命令隔离由上层 Seatbelt / bwrap 承担）。
func (b *Box) Start(cmd *exec.Cmd) error {
	if cmd == nil {
		return errors.New("procbox: nil cmd")
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	b.mu.Lock()
	b.cmd = cmd
	b.mu.Unlock()
	return nil
}

// StartFactory 在非 Windows 平台直接构建并启动子进程。
func (b *Box) StartFactory(build func() (*exec.Cmd, error)) (*exec.Cmd, error) {
	if build == nil {
		return nil, errors.New("procbox: nil cmd builder")
	}
	cmd, err := build()
	if err != nil {
		return nil, err
	}
	if err := b.Start(cmd); err != nil {
		return nil, err
	}
	return cmd, nil
}

// Wait 等待启动的命令结束。
func (b *Box) Wait() error {
	b.mu.Lock()
	cmd := b.cmd
	b.mu.Unlock()
	if cmd == nil {
		return errors.New("procbox: not started")
	}
	return cmd.Wait()
}

// Terminate 在非 Windows 平台为 no-op（进程组/信号终止由上层平台实现负责）。
func (b *Box) Terminate() error { return nil }

// Close 在非 Windows 平台为 no-op。
func (b *Box) Close() error { return nil }
