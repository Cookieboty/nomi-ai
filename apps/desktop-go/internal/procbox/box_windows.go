//go:build windows

package procbox

import (
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"sync/atomic"
	"syscall"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procCreateRestrictedToken = windows.NewLazySystemDLL("advapi32.dll").NewProc("CreateRestrictedToken")
	// 若当前宿主进程自身缺少调用 CreateProcessAsUser 的权限，首次降级后缓存该状态以免重复破坏带 pipe 的命令。
	restrictedTokenDisabled atomic.Bool
)

type platformState struct {
	job     windows.Handle
	origCmd *exec.Cmd
	runCmd  *exec.Cmd
	started bool
}

// Start 在 Windows 下创建受限令牌与 Job Object，并以 CREATE_SUSPENDED 启动子进程、
// 零竞态挂起入组后恢复主线程执行。
func (b *Box) Start(cmd *exec.Cmd) error {
	if cmd == nil {
		return errors.New("procbox: nil cmd")
	}

	b.mu.Lock()
	if b.started {
		b.mu.Unlock()
		return errors.New("procbox: already started")
	}
	b.mu.Unlock()

	job, err := createJobObject(b.policy)
	if err != nil {
		return fmt.Errorf("procbox: create job object: %w", err)
	}

	origAttr := cloneSysProcAttr(cmd.SysProcAttr)
	runCmd, err := b.startSuspended(cmd, origAttr, true)
	if err != nil {
		_ = windows.CloseHandle(job)
		return err
	}

	if err := b.attachAndResume(job, runCmd); err != nil {
		_ = windows.CloseHandle(job)
		return err
	}

	b.mu.Lock()
	b.job = job
	b.origCmd = cmd
	b.runCmd = runCmd
	b.started = true
	b.mu.Unlock()
	return nil
}

// StartFactory 支持带有 StdinPipe/StdoutPipe 的调用方：若携带 Restricted Token 启动遇到
// ERROR_PRIVILEGE_NOT_HELD 或 ERROR_ACCESS_DENIED，会先降级令牌状态并重新调用 build 重建管道后重试。
func (b *Box) StartFactory(build func() (*exec.Cmd, error)) (*exec.Cmd, error) {
	if build == nil {
		return nil, errors.New("procbox: nil cmd builder")
	}

	b.mu.Lock()
	if b.started {
		b.mu.Unlock()
		return nil, errors.New("procbox: already started")
	}
	b.mu.Unlock()

	job, err := createJobObject(b.policy)
	if err != nil {
		return nil, fmt.Errorf("procbox: create job object: %w", err)
	}

	cmd, err := build()
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}
	if cmd == nil {
		_ = windows.CloseHandle(job)
		return nil, errors.New("procbox: builder returned nil cmd")
	}

	origAttr := cloneSysProcAttr(cmd.SysProcAttr)
	runCmd, err := b.startSuspended(cmd, origAttr, false)
	if err != nil && isTokenDeniedErr(err) {
		restrictedTokenDisabled.Store(true)
		log.Printf("[procbox] restricted token start denied (%v); rebuilding cmd for job-only isolation", err)
		cmd, err = build()
		if err != nil {
			_ = windows.CloseHandle(job)
			return nil, err
		}
		if cmd == nil {
			_ = windows.CloseHandle(job)
			return nil, errors.New("procbox: builder returned nil cmd on retry")
		}
		origAttr = cloneSysProcAttr(cmd.SysProcAttr)
		runCmd, err = b.startSuspended(cmd, origAttr, false)
	}
	if err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}

	if err := b.attachAndResume(job, runCmd); err != nil {
		_ = windows.CloseHandle(job)
		return nil, err
	}

	b.mu.Lock()
	b.job = job
	b.origCmd = cmd
	b.runCmd = runCmd
	b.started = true
	b.mu.Unlock()
	return runCmd, nil
}

// Wait 等待实际启动的命令结束，并在内部发生了令牌降级克隆重试时把 ProcessState 同步回原 cmd。
func (b *Box) Wait() error {
	b.mu.Lock()
	orig := b.origCmd
	run := b.runCmd
	b.mu.Unlock()
	if run == nil {
		return errors.New("procbox: not started")
	}
	err := run.Wait()
	if orig != nil && orig != run && orig.ProcessState == nil {
		orig.ProcessState = run.ProcessState
	}
	return err
}

// Terminate 原子强杀 Job Object 内的整棵进程树（包含所有子进程与孙进程）。
func (b *Box) Terminate() error {
	b.mu.Lock()
	job := b.job
	b.mu.Unlock()
	if job == 0 {
		return nil
	}
	return windows.TerminateJobObject(job, 1)
}

// Close 释放 Job Object 句柄；受 JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE 约束，
// 残留子进程也会随最后一个句柄关闭被内核终止。
func (b *Box) Close() error {
	b.mu.Lock()
	job := b.job
	b.job = 0
	b.mu.Unlock()
	if job == 0 {
		return nil
	}
	return windows.CloseHandle(job)
}

func (b *Box) startSuspended(cmd *exec.Cmd, origAttr *syscall.SysProcAttr, allowInlineClone bool) (*exec.Cmd, error) {
	attr := cloneSysProcAttr(origAttr)
	attr.CreationFlags |= windows.CREATE_SUSPENDED

	var tok windows.Token
	if !restrictedTokenDisabled.Load() {
		t, terr := createRestrictedToken(b.policy.RestrictedTokenFlags)
		if terr != nil {
			if isTokenDeniedErr(terr) {
				restrictedTokenDisabled.Store(true)
				log.Printf("[procbox] CreateRestrictedToken denied (%v); degrading to job-only isolation", terr)
			} else {
				log.Printf("[procbox] CreateRestrictedToken failed (%v); degrading to job-only isolation", terr)
			}
		} else {
			tok = t
			attr.Token = syscall.Token(tok)
		}
	}

	cmd.SysProcAttr = attr
	err := cmd.Start()
	if tok != 0 {
		// 父进程在 CreateProcessAsUser 调用后立即关闭令牌句柄，避免句柄泄漏。
		_ = tok.Close()
	}

	if err != nil && tok != 0 && isTokenDeniedErr(err) {
		restrictedTokenDisabled.Store(true)
		if !allowInlineClone {
			return nil, err
		}
		log.Printf("[procbox] restricted token start denied (%v); retrying with job-only isolation", err)
		retryCmd := cloneCmdWithoutToken(cmd, origAttr)
		retryCmd.SysProcAttr.CreationFlags |= windows.CREATE_SUSPENDED
		if rerr := retryCmd.Start(); rerr != nil {
			return nil, rerr
		}
		cmd.Process = retryCmd.Process
		return retryCmd, nil
	}
	if err != nil {
		return nil, err
	}
	return cmd, nil
}

func (b *Box) attachAndResume(job windows.Handle, cmd *exec.Cmd) error {
	if cmd == nil || cmd.Process == nil {
		return errors.New("procbox: missing started process")
	}
	pid := uint32(cmd.Process.Pid)
	procHandle, err := windows.OpenProcess(windows.PROCESS_SET_QUOTA|windows.PROCESS_TERMINATE, false, pid)
	if err != nil {
		_ = cmd.Process.Kill()
		return fmt.Errorf("procbox: open process %d: %w", pid, err)
	}
	assignErr := windows.AssignProcessToJobObject(job, procHandle)
	_ = windows.CloseHandle(procHandle)
	if assignErr != nil {
		// fail-closed：未能入组的进程绝不允许继续执行。
		_ = cmd.Process.Kill()
		return fmt.Errorf("procbox: assign process %d to job: %w", pid, assignErr)
	}

	if err := resumeProcessThreads(pid); err != nil {
		_ = windows.TerminateJobObject(job, 1)
		_ = cmd.Process.Kill()
		return fmt.Errorf("procbox: resume threads for %d: %w", pid, err)
	}
	return nil
}

func createJobObject(policy WindowsPolicy) (windows.Handle, error) {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return 0, err
	}

	var ext windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	ext.BasicLimitInformation.LimitFlags = policy.JobLimitFlags
	ext.BasicLimitInformation.ActiveProcessLimit = policy.ActiveProcessLimit
	ext.JobMemoryLimit = policy.JobMemoryBytes
	// -race 构建里 TSan 的影子内存也计入 Job 提交内存，加余量免得抢在程序自己的上限之前 OOM（正式构建余量为 0）。
	// 只在这里加：BuildWindowsPolicy 仍是纯函数，box_plan_test 的精确字节期望不变。
	if policy.JobMemoryBytes > 0 {
		ext.JobMemoryLimit += raceJobMemorySlack
	}
	if _, err := windows.SetInformationJobObject(
		job,
		windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&ext)),
		uint32(unsafe.Sizeof(ext)),
	); err != nil {
		_ = windows.CloseHandle(job)
		return 0, err
	}

	if policy.UIRestrictionFlags != 0 {
		ui := windows.JOBOBJECT_BASIC_UI_RESTRICTIONS{
			UIRestrictionsClass: policy.UIRestrictionFlags,
		}
		if _, err := windows.SetInformationJobObject(
			job,
			windows.JobObjectBasicUIRestrictions,
			uintptr(unsafe.Pointer(&ui)),
			uint32(unsafe.Sizeof(ui)),
		); err != nil {
			_ = windows.CloseHandle(job)
			return 0, err
		}
	}

	return job, nil
}

func createRestrictedToken(flags uint32) (windows.Token, error) {
	var procTok windows.Token
	if err := windows.OpenProcessToken(
		windows.CurrentProcess(),
		windows.TOKEN_DUPLICATE|windows.TOKEN_ASSIGN_PRIMARY|windows.TOKEN_QUERY,
		&procTok,
	); err != nil {
		if err2 := windows.OpenProcessToken(
			windows.CurrentProcess(),
			windows.TOKEN_DUPLICATE|windows.TOKEN_QUERY,
			&procTok,
		); err2 != nil {
			return 0, err
		}
	}
	defer procTok.Close()

	var restricted windows.Token
	r1, _, callErr := procCreateRestrictedToken.Call(
		uintptr(procTok),
		uintptr(flags),
		0,
		0,
		0,
		0,
		0,
		0,
		uintptr(unsafe.Pointer(&restricted)),
	)
	if r1 == 0 {
		if callErr != nil && callErr != windows.ERROR_SUCCESS {
			return 0, callErr
		}
		return 0, errors.New("CreateRestrictedToken failed")
	}
	return restricted, nil
}

func resumeProcessThreads(pid uint32) error {
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPTHREAD, 0)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(snap)

	var te windows.ThreadEntry32
	te.Size = uint32(unsafe.Sizeof(te))
	if err := windows.Thread32First(snap, &te); err != nil {
		return err
	}

	resumed := 0
	var lastErr error
	for {
		if te.OwnerProcessID == pid {
			th, err := windows.OpenThread(windows.THREAD_SUSPEND_RESUME, false, te.ThreadID)
			if err != nil {
				lastErr = err
			} else {
				_, rerr := windows.ResumeThread(th)
				_ = windows.CloseHandle(th)
				if rerr != nil {
					lastErr = rerr
				} else {
					resumed++
				}
			}
		}
		te.Size = uint32(unsafe.Sizeof(te))
		if err := windows.Thread32Next(snap, &te); err != nil {
			if errors.Is(err, windows.ERROR_NO_MORE_FILES) {
				break
			}
			return err
		}
	}

	if resumed == 0 {
		if lastErr != nil {
			return lastErr
		}
		return errors.New("no thread found to resume")
	}
	return nil
}

func isTokenDeniedErr(err error) bool {
	return errors.Is(err, windows.ERROR_PRIVILEGE_NOT_HELD) || errors.Is(err, windows.ERROR_ACCESS_DENIED)
}

func cloneSysProcAttr(src *syscall.SysProcAttr) *syscall.SysProcAttr {
	if src == nil {
		return &syscall.SysProcAttr{}
	}
	cp := *src
	return &cp
}

func cloneCmdWithoutToken(src *exec.Cmd, origAttr *syscall.SysProcAttr) *exec.Cmd {
	cp := &exec.Cmd{
		Path:       src.Path,
		Args:       append([]string(nil), src.Args...),
		Env:        append([]string(nil), src.Env...),
		Dir:        src.Dir,
		Stdin:      src.Stdin,
		Stdout:     src.Stdout,
		Stderr:     src.Stderr,
		ExtraFiles: append([]*os.File(nil), src.ExtraFiles...),
		WaitDelay:  src.WaitDelay,
		Cancel:     src.Cancel,
	}
	attr := cloneSysProcAttr(origAttr)
	attr.Token = 0
	cp.SysProcAttr = attr
	return cp
}
