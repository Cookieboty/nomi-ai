// Package procbox 提供跨平台子进程原生沙箱封装。
//
// Windows 下组合 Job Object（进程树强杀、活跃进程上限、作业内存上限、UI/剪贴板限制）
// 与 Restricted Token（禁用高危特权、管理员 SID 转 deny-only）并以 CREATE_SUSPENDED
// 零竞态挂起入组；非 Windows 平台为透明直通包装（各平台自身的路径/FS 隔离由上层负责）。
package procbox

import "sync"

// Profile 定义进程沙箱隔离档位。
type Profile string

const (
	// ProfileStrict 适用于代码执行、文件解析等不可信/独立计算 worker：
	// 开启全 8 项 UI 隔离，并施加更严格的活跃进程数与作业内存上限。
	ProfileStrict Profile = "strict"

	// ProfileCLI 适用于 Agent CLI、shell、MCP stdio 等子进程：
	// 保留剪贴板与句柄访问，开启 5 项系统级 UI 隔离与活跃进程数上限。
	ProfileCLI Profile = "cli"
)

// Windows Job Object / UI Restriction / Restricted Token 标志常量（与 Win32 API 一致）。
const (
	JobLimitActiveProcess           uint32 = 0x00000008
	JobLimitJobMemory               uint32 = 0x00000200
	JobLimitDieOnUnhandledException uint32 = 0x00000400
	JobLimitBreakawayOK             uint32 = 0x00000800
	JobLimitSilentBreakawayOK       uint32 = 0x00001000
	JobLimitKillOnJobClose          uint32 = 0x00002000

	UILimitHandles          uint32 = 0x00000001
	UILimitReadClipboard    uint32 = 0x00000002
	UILimitWriteClipboard   uint32 = 0x00000004
	UILimitSystemParameters uint32 = 0x00000008
	UILimitDisplaySettings  uint32 = 0x00000010
	UILimitGlobalAtoms      uint32 = 0x00000020
	UILimitDesktop          uint32 = 0x00000040
	UILimitExitWindows      uint32 = 0x00000080

	TokenDisableMaxPrivilege uint32 = 0x00000001
	TokenSandboxInert        uint32 = 0x00000002
	TokenLuaToken            uint32 = 0x00000004
)

const (
	defaultStrictMaxProcesses uint32  = 16
	defaultStrictMemoryBytes  uintptr = 512 << 20 // 512 MiB
	defaultCLIMaxProcesses    uint32  = 256
)

// Config 是 Box 的隔离配置。
type Config struct {
	Profile        Profile
	MaxProcesses   uint32
	JobMemoryBytes uintptr
}

// WindowsPolicy 是纯函数 BuildWindowsPolicy 计算出的 Windows 沙箱策略，
// 供 box_windows.go 应用到 Job Object 与 Restricted Token，也供跨平台单测验证。
type WindowsPolicy struct {
	Profile              Profile
	JobLimitFlags        uint32
	UIRestrictionFlags   uint32
	ActiveProcessLimit   uint32
	JobMemoryBytes       uintptr
	RestrictedTokenFlags uint32
}

// BuildWindowsPolicy 根据 Config 纯计算 Windows 沙箱策略（无任何 OS 系统调用）。
func BuildWindowsPolicy(cfg Config) WindowsPolicy {
	prof := cfg.Profile
	if prof == "" {
		prof = ProfileStrict
	}

	p := WindowsPolicy{
		Profile:              prof,
		JobLimitFlags:        JobLimitKillOnJobClose | JobLimitDieOnUnhandledException,
		RestrictedTokenFlags: TokenDisableMaxPrivilege | TokenLuaToken,
	}

	switch prof {
	case ProfileCLI:
		maxProc := cfg.MaxProcesses
		if maxProc == 0 {
			maxProc = defaultCLIMaxProcesses
		}
		p.ActiveProcessLimit = maxProc
		p.JobLimitFlags |= JobLimitActiveProcess
		if cfg.JobMemoryBytes > 0 {
			p.JobMemoryBytes = cfg.JobMemoryBytes
			p.JobLimitFlags |= JobLimitJobMemory
		}
		p.UIRestrictionFlags = UILimitSystemParameters |
			UILimitDisplaySettings |
			UILimitGlobalAtoms |
			UILimitDesktop |
			UILimitExitWindows
	default: // ProfileStrict 及未知档位均按最严格策略收敛（fail-closed）
		maxProc := cfg.MaxProcesses
		if maxProc == 0 {
			maxProc = defaultStrictMaxProcesses
		}
		p.ActiveProcessLimit = maxProc
		p.JobLimitFlags |= JobLimitActiveProcess

		mem := cfg.JobMemoryBytes
		if mem == 0 {
			mem = defaultStrictMemoryBytes
		}
		p.JobMemoryBytes = mem
		p.JobLimitFlags |= JobLimitJobMemory

		p.UIRestrictionFlags = UILimitHandles |
			UILimitReadClipboard |
			UILimitWriteClipboard |
			UILimitSystemParameters |
			UILimitDisplaySettings |
			UILimitGlobalAtoms |
			UILimitDesktop |
			UILimitExitWindows
	}

	return p
}

// Box 封装跨平台子进程隔离容器。
type Box struct {
	cfg    Config
	policy WindowsPolicy

	mu sync.Mutex
	platformState
}

// New 创建进程沙箱容器。
func New(cfg Config) *Box {
	return &Box{
		cfg:    cfg,
		policy: BuildWindowsPolicy(cfg),
	}
}

// Policy 返回计算后的 Windows 策略。
func (b *Box) Policy() WindowsPolicy {
	return b.policy
}
