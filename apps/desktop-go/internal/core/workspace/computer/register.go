package computer

import (
	"context"
	"runtime"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
)

// VisionOption：设置页里可选的视觉模型
type VisionOption struct {
	Ref      string `json:"ref"`
	Label    string `json:"label"`
	Provider string `json:"provider"`
}

// RegisterOptions：处理函数用到的外部依赖
type RegisterOptions struct {
	// VisionModels：能看图的模型（网关）；nil = 空列表
	VisionModels func() []VisionOption
	// Stop：完整的紧急停止（与快捷键同一个流程：停命令、中止那几轮对话、agent 的 MCP 会话、撤确认卡）；
	// nil = 只停这台服务里的命令
	Stop func()
	// Shortcut：紧急停止快捷键：注册上的（"" = 没有）与失败原因
	Shortcut func() (accel, err string)
	// AutoApprove / SetAutoApprove：桌面操作是否「始终允许」（desktop 的工具权限）
	AutoApprove    func() bool
	SetAutoApprove func(bool)
}

// Register：契约 media 域 computer.* 过程（设置 → Computer Use），并把「谁在操作桌面」推给对话窗口
func Register(r *contract.Router, s *Service, o RegisterOptions) {
	contract.CallTyped(r, gen.ProcComputerState, func(ctx context.Context, _ contract.Caller, in gen.ComputerStateInputT) (gen.ComputerStateOutputT, error) {
		refresh := in.Refresh != nil && *in.Refresh
		fresh := in.Fresh != nil && *in.Fresh
		return contract.Transcode[gen.ComputerStateOutputT](s.State(ctx, refresh, fresh, o))
	})
	contract.CallTyped(r, gen.ProcComputerInstall, func(ctx context.Context, _ contract.Caller, in gen.ComputerInstallInputT) (gen.ComputerInstallOutputT, error) {
		scope := ""
		if in.Scope != nil {
			scope = *in.Scope
		}
		res, err := s.Install(ctx, scope)
		if err != nil {
			return gen.ComputerInstallOutput{Log: err.Error()}, nil
		}
		return contract.Transcode[gen.ComputerInstallOutputT](res)
	})
	contract.CallTyped(r, gen.ProcComputerOpenGuide, func(ctx context.Context, _ contract.Caller, _ gen.ComputerOpenGuideInputT) (gen.ComputerOpenGuideOutputT, error) {
		g, err := s.OpenGuide(ctx)
		if err != nil {
			return gen.ComputerOpenGuideOutput{Guide: "error: " + err.Error()}, nil
		}
		return gen.ComputerOpenGuideOutput{Guide: g}, nil
	})
	contract.CallTyped(r, gen.ProcComputerUpdateSettings, func(ctx context.Context, _ contract.Caller, in gen.ComputerUpdateSettingsInputT) (gen.ComputerUpdateSettingsOutputT, error) {
		var p SettingsPatch
		p.CliEnabled = in.CliEnabled
		p.VisionModel = in.VisionModel
		if in.BlockedApps != nil {
			b := in.BlockedApps
			p.BlockedApps = &b
		}
		p.Redact = in.Redact
		p.Sandbox = in.Sandbox
		p.StopShortcut = in.StopShortcut
		if in.AutoApprove != nil && o.SetAutoApprove != nil {
			o.SetAutoApprove(*in.AutoApprove)
		}
		if _, err := s.UpdateSettings(p); err != nil {
			return gen.ComputerUpdateSettingsOutput{}, err
		}
		return contract.Transcode[gen.ComputerUpdateSettingsOutputT](s.State(ctx, false, false, o))
	})
	contract.CallTyped(r, gen.ProcComputerActive, func(context.Context, contract.Caller, gen.ComputerActiveInputT) (gen.ComputerActiveOutputT, error) {
		return gen.ComputerActiveOutput{Active: contract.NonNilSlice(s.Active())}, nil
	})
	contract.CallTyped(r, gen.ProcComputerStop, func(context.Context, contract.Caller, gen.ComputerStopInputT) (gen.ComputerStopOutputT, error) {
		if o.Stop != nil {
			o.Stop()
		} else {
			s.StopAll()
		}
		return true, nil
	})
	contract.CallTyped(r, gen.ProcComputerSandboxAction, func(ctx context.Context, _ contract.Caller, in gen.ComputerSandboxActionInputT) (gen.ComputerSandboxActionOutputT, error) {
		if err := s.SandboxAction(ctx, in.Name, in.Action); err != nil {
			return gen.ComputerSandboxActionOutput{Ok: false, Message: err.Error()}, nil
		}
		return gen.ComputerSandboxActionOutput{Ok: true, Message: ""}, nil
	})
	s.OnActivity(func() { r.Emit("computer.activity", map[string]any{"active": s.Active()}) })
	s.OnStateChange(func() { r.Emit("computer.changed", map[string]any{}) })
}

// State：Computer Use 页的状态。refresh 重新查 npm；fresh 重新读本机版本和系统权限
// （否则几秒内复用上一次的结果，避免页面被焦点事件反复拉起 agent-desktop）。
func (s *Service) State(ctx context.Context, refresh, fresh bool, o RegisterOptions) map[string]any {
	bin := s.Bin()
	ver := ""
	perms := map[string]string{}
	if bin != "" {
		ver, perms = s.hostProbe(ctx, bin, refresh || fresh)
	}
	v := s.versionInfo(ctx, refresh, bin, ver)
	sandboxes, sandboxSupported := []SandboxInfo{}, false
	permApp := s.PermissionApp()
	if v.Installed && runtime.GOOS == "darwin" {
		sandboxes, sandboxSupported = s.Sandboxes(ctx)
	}
	vm := []VisionOption{}
	if o.VisionModels != nil {
		vm = o.VisionModels()
	}
	st := s.Settings()
	accel, accelErr := "", ""
	if o.Shortcut != nil {
		accel, accelErr = o.Shortcut()
	}
	blocked := st.BlockedApps
	if blocked == nil {
		blocked = []string{}
	}
	return map[string]any{
		"platform": runtime.GOOS, "installed": v.Installed, "path": v.Path, "version": v.Version, "latest": v.Latest,
		"updateAvailable": v.UpdateAvailable, "newerMajor": v.NewerMajor, "supportedMajor": v.SupportedMajor,
		"unsupported": v.Unsupported, "npmAvailable": v.NpmAvailable, "installing": v.Installing,
		"permissions": perms, "permissionApp": permApp, "wayland": s.Wayland(), "cliEnabled": st.CliEnabled,
		"active": s.Active(), "visionModel": st.VisionModel, "visionModels": vm, "blockedApps": blocked,
		"redact": st.Redact, "sandbox": st.Sandbox, "sandboxes": sandboxes, "sandboxSupported": sandboxSupported,
		"stopShortcut": st.StopShortcut, "stopShortcutActive": accel, "stopShortcutError": accelErr,
		"defaultStopShortcut": DefaultStopShortcut, "autoApprove": o.AutoApprove != nil && o.AutoApprove(),
	}
}
