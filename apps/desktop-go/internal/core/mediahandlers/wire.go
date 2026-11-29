package mediahandlers

import (
	"encoding/json"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/chatnav"
	"path/filepath"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/security"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/services"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/media/tts"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/media/tts/edge"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/media/voice"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// ConfigAdapter：ConfigService 的 voiceSettings 读写（原样对象：未知键 / 键序保留）
type ConfigAdapter struct{ C *services.ConfigService }

func (a ConfigAdapter) GetVoiceSettings() *util.Obj {
	vs := a.C.GetConfig().VoiceSettings
	if vs.Raw != nil {
		return vs.Raw.Clone()
	}
	b, _ := json.Marshal(vs)
	v, _ := util.Parse(b)
	o, _ := v.(*util.Obj)
	return o
}

func (a ConfigAdapter) SetVoiceSettings(v *util.Obj) {
	_ = a.C.UpdateConfig(map[string]any{"voiceSettings": json.RawMessage(util.Stringify(v))})
}

func (a ConfigAdapter) Save() error { return a.C.Save() }

// WireDeps：main.go 提供的宿主能力
type WireDeps struct {
	UserData  string
	Router    *contract.Router
	Config    *services.ConfigService
	Env       map[string]string
	T         func(key string, args ...any) string
	Logf      func(string, ...any)
	LocalOnly func() bool
	Audit     func(voice.AuditEvent)
	OpenChat  func()
	// OpenChatOnceLoaded：打开对话窗口，页面还在加载时返回 did-finish-load 登记函数（nil = 已加载完）
	OpenChatOnceLoaded func() func(fn func())
	DefaultWakePhrase  func() string
	// AI runtime 的 listProviders / providerCredentials（= gateway；见 GatewayProviders / GatewayCredentials）
	Providers   func() []voice.Provider
	Credentials func(id string) *voice.Credentials
}

// Wire 构造 TtsService / VoiceService 并注册契约过程
func Wire(d WireDeps) (*voice.Service, *tts.Service) {
	r := d.Router
	sendToMascot := func(cmd *util.Obj) { r.Emit("mascot.command", cmd) }
	ttsSvc := tts.New(tts.Deps{
		UserData:     d.UserData,
		Env:          d.Env,
		Edge:         edge.NewService(edge.NewClient(nil), time.Now),
		SendToMascot: sendToMascot,
		T:            d.T,
		Logf:         d.Logf,
	})
	voiceSvc := voice.NewService(voice.Deps{
		Root:        filepath.Join(d.UserData, "voice"),
		Secrets:     security.NewSecretBox("voice"),
		Providers:   d.Providers,
		Credentials: d.Credentials,
		LocalOnly:   d.LocalOnly,
		Audit:       d.Audit,
		OpenChat: func() func(func()) {
			if d.OpenChatOnceLoaded != nil {
				return d.OpenChatOnceLoaded()
			}
			d.OpenChat()
			return nil
		},
		Publish:           r.Emit,
		PublishChat:       func(n string, p any) { r.EmitTo(n, p, "chat") },
		SendToMascot:      sendToMascot,
		DefaultWakePhrase: d.DefaultWakePhrase,
		T:                 d.T,
		Logf:              d.Logf,
	})
	Install(r, Deps{
		Voice:  voiceSvc,
		TTS:    ttsSvc,
		Mascot: ConfigAdapter{d.Config},
		Logf:   d.Logf,
		OpenVoiceSettings: func() {
			chatnav.OpenRoute(r, d.OpenChat, "voice")
		},
	})
	return voiceSvc, ttsSvc
}
