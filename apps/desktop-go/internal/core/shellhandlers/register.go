// Package shellhandlers 把 theme/locale/startup/onboarding 等契约 shell 域的过程挂到 Router。
package shellhandlers

import (
	"context"
	"path/filepath"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/onboarding"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/services"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/settings"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/startup"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/theme"
)

type Deps struct {
	UserData    string
	Router      *contract.Router
	OpenChat    func()
	SystemLangs []string
	IsDark      func() bool
	// LiveWindows：宿主存活窗口数（= host.liveWindows；onboarding.mascot 据此判断送达）
	LiveWindows func() int
	// ThemeDialogs：主题包导入 / 导出的系统对话框
	ThemeDialogs ThemeDialogs
}

type Bundle struct {
	Theme      *theme.Service
	Startup    *startup.Service
	Onboarding *onboarding.Service
	Locale     *i18n.Service
	Config     *services.ConfigService
	Settings   *settings.Store
	// OnLocaleChange：界面语言变化后回调（= i18n.onChange，人设据此重算）
	OnLocaleChange []func()
	// OnStartupChange：启动偏好变化后回调（= startup.onChange，宿主据此显隐桌面角色）
	OnStartupChange []func(startup.State)
	// ConversationWrites：会话写入的进行情况（退出前等对话窗口排着的写入写完）
	ConversationWrites *ConversationWrites
	// Conversations：会话存储（首启迁移改元信息用；与契约过程共用同一个实例）
	Conversations       *convstore.Store
	ConversationRuntime *mainchat.Registry
	// RuntimeListeners：运行时装好之后才挂上的订阅者（手机控制面的会话适配器，见 wireMobilecpSessions）。
	// 推给对话窗口的事件照旧先走；这里是同在一条链上的第二份。
	RuntimeListeners *RuntimeListeners
}

func Install(d Deps) *Bundle {
	r := d.Router
	b := &Bundle{
		Config:   services.NewConfig(d.UserData),
		Settings: settings.New(filepath.Join(d.UserData, "settings.json")),
	}
	b.Theme = theme.New(filepath.Join(d.UserData, "theme.json"), d.IsDark, func(s theme.State) {
		r.Emit("theme.changed", s)
	})
	b.Startup = startup.New(filepath.Join(d.UserData, "startup.json"), func(s startup.State) {
		r.Emit("startup.changed", s)
		for _, fn := range b.OnStartupChange {
			fn(s)
		}
	})
	b.Locale = i18n.New(filepath.Join(d.UserData, "locale.json"), d.SystemLangs, func(s i18n.State) {
		r.Emit("locale.changed", s)
		for _, fn := range b.OnLocaleChange {
			fn()
		}
	})
	b.Onboarding = onboarding.New(d.UserData, d.OpenChat, func(s onboarding.State) {
		r.Emit("onboarding.show", s)
	}, func(p onboarding.Profile) {
		r.Emit("onboarding.profileChanged", p)
	})
	b.Onboarding.SetMascotPorts(onboarding.MascotPorts{Publish: r.Emit, LiveWindows: d.LiveWindows})

	InstallMigration(r, d.UserData)
	b.Conversations = convstore.New(d.UserData)
	b.RuntimeListeners = &RuntimeListeners{}
	b.ConversationRuntime = InstallConversationRuntimeWith(r, b.Conversations, b.RuntimeListeners)
	b.ConversationWrites = InstallConversations(r, b.Conversations, b.ConversationRuntime)
	installConversationExport(r, d.ThemeDialogs)

	contract.CallTyped(r, gen.ProcThemeGet, func(context.Context, contract.Caller, gen.ThemeGetInputT) (gen.ThemeGetOutputT, error) {
		return contract.Transcode[gen.ThemeGetOutputT](b.Theme.Get())
	})
	contract.CallTyped(r, gen.ProcThemeSet, func(_ context.Context, _ contract.Caller, in gen.ThemeSetInputT) (gen.ThemeSetOutputT, error) {
		st, err := b.Theme.Set(in.Pref)
		if err != nil {
			return gen.ThemeSetOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
		}
		return contract.Transcode[gen.ThemeSetOutputT](st)
	})

	installCustomThemes(r, b.Theme, d.ThemeDialogs)

	contract.CallTyped(r, gen.ProcStartupGet, func(context.Context, contract.Caller, gen.StartupGetInputT) (gen.StartupGetOutputT, error) {
		return contract.Transcode[gen.StartupGetOutputT](b.Startup.Get())
	})
	contract.CallTyped(r, gen.ProcStartupSet, func(_ context.Context, _ contract.Caller, in gen.StartupSetInputT) (gen.StartupSetOutputT, error) {
		patch := map[string]any{}
		if in.DefaultView != nil {
			patch["defaultView"] = *in.DefaultView
		}
		if in.CloseMain != nil {
			patch["closeMain"] = *in.CloseMain
		}
		if in.ShowMascot != nil {
			patch["showMascot"] = *in.ShowMascot
		}
		st, err := b.Startup.Set(patch)
		if err != nil {
			return gen.StartupSetOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
		}
		return contract.Transcode[gen.StartupSetOutputT](st)
	})

	contract.CallTyped(r, gen.ProcLocaleGet, func(context.Context, contract.Caller, gen.LocaleGetInputT) (gen.LocaleGetOutputT, error) {
		return contract.Transcode[gen.LocaleGetOutputT](b.Locale.Get())
	})
	contract.CallTyped(r, gen.ProcLocaleSet, func(_ context.Context, _ contract.Caller, in gen.LocaleSetInputT) (gen.LocaleSetOutputT, error) {
		st, err := b.Locale.Set(in.Pref)
		if err != nil {
			return gen.LocaleSetOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
		}
		return contract.Transcode[gen.LocaleSetOutputT](st)
	})
	contract.CallTyped(r, gen.ProcLocaleDict, func(context.Context, contract.Caller, gen.LocaleDictInputT) (gen.LocaleDictOutputT, error) {
		return b.Locale.Dict(), nil
	})

	contract.CallTyped(r, gen.ProcOnboardingGet, func(context.Context, contract.Caller, gen.OnboardingGetInputT) (gen.OnboardingGetOutputT, error) {
		return contract.Transcode[gen.OnboardingGetOutputT](b.Onboarding.Get())
	})
	contract.CallTyped(r, gen.ProcOnboardingComplete, func(_ context.Context, _ contract.Caller, in gen.OnboardingCompleteInputT) (gen.OnboardingCompleteOutputT, error) {
		return contract.Transcode[gen.OnboardingCompleteOutputT](b.Onboarding.Complete(in.Skipped != nil && *in.Skipped))
	})
	contract.CallTyped(r, gen.ProcOnboardingReopen, func(context.Context, contract.Caller, gen.OnboardingReopenInputT) (gen.OnboardingReopenOutputT, error) {
		return contract.Transcode[gen.OnboardingReopenOutputT](b.Onboarding.Reopen())
	})
	contract.CallTyped(r, gen.ProcOnboardingProfile, func(context.Context, contract.Caller, gen.OnboardingProfileInputT) (gen.OnboardingProfileOutputT, error) {
		out, err := contract.Transcode[gen.OnboardingProfileOutputT](b.Onboarding.Profile())
		if err != nil {
			return gen.OnboardingProfileOutputT{}, err
		}
		out.Interests = contract.NonNilSlice(out.Interests)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcOnboardingSetProfile, func(_ context.Context, _ contract.Caller, in gen.OnboardingSetProfileInputT) (gen.OnboardingSetProfileOutputT, error) {
		out, err := contract.Transcode[gen.OnboardingSetProfileOutputT](b.Onboarding.SetProfile(in.Role, in.Interests))
		if err != nil {
			return gen.OnboardingSetProfileOutputT{}, err
		}
		out.Interests = contract.NonNilSlice(out.Interests)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcOnboardingMascot, func(_ context.Context, _ contract.Caller, in gen.OnboardingMascotInputT) (gen.OnboardingMascotOutputT, error) {
		return b.Onboarding.Mascot(in), nil
	})

	return b
}
