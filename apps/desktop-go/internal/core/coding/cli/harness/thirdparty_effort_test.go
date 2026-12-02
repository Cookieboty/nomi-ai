package harness

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/ports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 第三方模型的 agent 标签：思考深度与 Nomi 对话同一套（网关按模型能力给档位，off 不给选，默认第二档），
// 档位登记在网关的标签绑定上，由网关写进上游请求。

type effortGateway struct {
	mu      sync.Mutex
	models  []ports.GatewayModel
	updates []string // "model|effort"
	notify  chan struct{}
}

func (g *effortGateway) Defaults(string) ports.GatewayDefaults {
	m := "maas/deepseek-v4.1-flash"
	return ports.GatewayDefaults{Source: "thirdParty", Model: &m}
}
func (g *effortGateway) Launch(string, string, string, *ports.GatewayLaunchOpts) *ports.GatewayLaunch {
	return nil
}
func (g *effortGateway) OfficialEnv(env *util.Obj) *util.Obj { return env }
func (g *effortGateway) Models() []ports.GatewayModel        { return g.models }
func (g *effortGateway) ReleaseAgent(string, string)         {}
func (g *effortGateway) ReleaseTab(string, string, *float64) {}
func (g *effortGateway) LaunchForTab(string, string, string, *string, *bool) (*ports.GatewayTabLaunch, error) {
	return nil, nil
}
func (g *effortGateway) UpdateTab(_, _, model string, effort *string) (bool, error) {
	e := ""
	if effort != nil {
		e = *effort
	}
	g.mu.Lock()
	g.updates = append(g.updates, model+"|"+e)
	ch := g.notify
	g.mu.Unlock()
	if ch != nil {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	return true, nil
}
func (g *effortGateway) waitUpdates(t *testing.T, want int) []string {
	t.Helper()
	deadline := time.Now().Add(2 * time.Second)
	for {
		g.mu.Lock()
		n := len(g.updates)
		snap := append([]string{}, g.updates...)
		g.mu.Unlock()
		if n >= want {
			return snap
		}
		if !time.Now().Before(deadline) {
			t.Fatalf("timed out waiting for %d gateway updates, got %v", want, snap)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func effortTestOrch(t *testing.T) (*Orchestrator, *effortGateway) {
	t.Helper()
	tmp, _ := filepath.EvalSymlinks(t.TempDir())
	_ = os.MkdirAll(filepath.Join(tmp, "docs", "nomi"), 0o755)
	idle := 0.0
	gw := &effortGateway{
		notify: make(chan struct{}, 16),
		models: []ports.GatewayModel{
			{Ref: "maas/deepseek-v4.1-flash", Provider: "MAAS", Label: "deepseek-v4.1-flash",
				Thinking: &ports.GatewayThinking{Levels: []string{"off", "low", "medium", "high"}, Default: "low"}},
			{Ref: "maas/grok-4.7", Provider: "MAAS", Label: "grok-4.7",
				Thinking: &ports.GatewayThinking{Levels: []string{"low", "medium", "high"}, Default: "medium"}},
			{Ref: "maas/grok-4.8", Provider: "MAAS", Label: "grok-4.8",
				Thinking: &ports.GatewayThinking{Levels: []string{"low", "medium", "high", "xhigh"}, Default: "high"}},
			// 只有开 / 关的模型：去掉 off 后不到两档 = 不能调
			{Ref: "maas/glm-5.3", Provider: "MAAS", Label: "glm-5.3",
				Thinking: &ports.GatewayThinking{Levels: []string{"off", "on"}, Default: "on"}},
			{Ref: "maas/plain", Provider: "MAAS", Label: "plain"},
			{Ref: "relay/claude-opus-5-5", Provider: "Relay", Label: "claude-opus-5-5", NativeClient: "claude",
				Thinking: &ports.GatewayThinking{Levels: []string{"low", "medium", "high", "xhigh", "max"}, Default: "medium"}},
			{Ref: "relay/my-opus", Provider: "Relay", Label: "my-opus", NativeClient: "claude",
				Thinking: &ports.GatewayThinking{Levels: []string{"low", "medium", "high", "xhigh", "max"}, Default: "medium"}},
			{Ref: "relay/gpt-5", Provider: "Relay", Label: "gpt-5", NativeClient: "codex",
				Thinking: &ports.GatewayThinking{Levels: []string{"minimal", "low", "medium", "high"}, Default: "low"}},
			{Ref: "relay/kimi-k3", Provider: "Relay", Label: "kimi-k3", NativeClient: "kimi",
				Thinking: &ports.GatewayThinking{Levels: []string{"low", "high", "max"}, Default: "high"}},
			{Ref: "relay/minimax-m3.1-flash", Provider: "Relay", Label: "minimax-m3.1-flash", NativeClient: "minimax",
				Thinking: &ports.GatewayThinking{Levels: []string{"low", "medium", "high", "xhigh", "max"}, Default: "medium"}},
		},
	}
	o := New(Deps{
		Root:             filepath.Join(tmp, "harness"),
		Home:             tmp,
		DefaultCwd:       filepath.Join(tmp, "docs", "nomi"),
		LegacyDefaultCwd: filepath.Join(tmp, "docs"),
		Logger:           nopLogger{},
		Ports:            nopPorts{},
		IdleReclaimMs:    &idle,
		Gateway:          gw,
	})
	return o, gw
}

func bindEffortOf(o *Orchestrator, id string) string {
	return derefStr(o.effectiveOverrides(o.tab(id)).bindEffort)
}

func TestThirdPartyTabEffortFollowsGatewayCapabilities(t *testing.T) {
	o, gw := effortTestOrch(t)
	defer o.Dispose()
	tab := o.CreateTab(util.NewObj("backend", "codex", "source", "thirdParty"))
	id := str(tab, "id")
	if s := o.sourceOf(o.tab(id)); s != "thirdParty" {
		t.Fatalf("source=%s", s)
	}
	o.SetTabModel(id, "maas/deepseek-v4.1-flash", "thirdParty")
	// 没选过：发模型默认降一档（medium）
	if got := bindEffortOf(o, id); got != "medium" {
		t.Fatalf("default bind effort=%q want medium", got)
	}
	o.SetTabReasoningEffort(id, "high")
	if got := str(o.tab(id), "reasoningEffort"); got != "high" {
		t.Fatalf("stored=%q", got)
	}
	ov := o.effectiveOverrides(o.tab(id))
	if derefStr(ov.bindEffort) != "high" || ov.effort != nil {
		t.Fatalf("bindEffort=%q effort=%v: third-party effort must go to the gateway binding, not CLI args", derefStr(ov.bindEffort), ov.effort)
	}
	// 不在这个模型档位里的、以及「不思考」都不给选
	for _, bad := range []string{"xhigh", "off"} {
		err := func() (msg string) {
			defer func() {
				if r := recover(); r != nil {
					msg = "thrown"
				}
			}()
			o.SetTabReasoningEffort(id, bad)
			return ""
		}()
		if err == "" {
			t.Fatalf("level %q should be rejected", bad)
		}
	}
	// 换到同样支持 high 的模型：档位留着
	o.SetTabModel(id, "maas/grok-4.7", "thirdParty")
	if got := bindEffortOf(o, id); got != "high" {
		t.Fatalf("after switching to grok bind=%q want high", got)
	}
	// 换到不能调的模型：不发档位
	o.SetTabModel(id, "maas/glm-5.3", "thirdParty")
	if got := bindEffortOf(o, id); got != "" {
		t.Fatalf("toggle-only model bind=%q want none", got)
	}
	o.SetTabModel(id, "maas/plain", "thirdParty")
	if got := bindEffortOf(o, id); got != "" {
		t.Fatalf("plain model bind=%q want none", got)
	}

	// 已经跑着（绑定已登记）时改档位：立刻更新绑定，不等重启
	o.SetTabModel(id, "maas/grok-4.7", "thirdParty")
	o.mu.Lock()
	o.tabBindings[id] = &tabBinding{generation: 1, model: "maas/grok-4.7", effort: "medium"}
	o.mu.Unlock()
	o.SetTabReasoningEffort(id, "low")
	updates := gw.waitUpdates(t, 1)
	if len(updates) == 0 || updates[len(updates)-1] != "maas/grok-4.7|low" {
		t.Fatalf("binding updates=%v want last maas/grok-4.7|low", updates)
	}
	// 恢复默认：绑定回到模型默认档
	o.SetTabReasoningEffort(id, nil)
	updates = gw.waitUpdates(t, 2)
	if last := updates[len(updates)-1]; !strings.HasSuffix(last, "|medium") {
		t.Fatalf("restore default: last update %q want medium", last)
	}
}

func TestThirdPartyEffortClampedOnModelSwitchAndInheritedOnNewTab(t *testing.T) {
	o, _ := effortTestOrch(t)
	defer o.Dispose()

	tab := o.CreateTab(util.NewObj("backend", "codex", "source", "thirdParty"))
	id := str(tab, "id")
	o.SetTabModel(id, "maas/grok-4.8", "thirdParty")
	o.SetTabReasoningEffort(id, "xhigh")

	// 4 档（xhigh）切到 3 档（low,medium,high）时就近钳制到 high
	o.SetTabModel(id, "maas/grok-4.7", "thirdParty")
	if got := str(o.tab(id), "reasoningEffort"); got != "high" {
		t.Fatalf("clamped stored effort=%q want high", got)
	}
	if got := bindEffortOf(o, id); got != "high" {
		t.Fatalf("clamped bind effort=%q want high", got)
	}

	// 在 4 档模型选 medium，切回 3 档仍保持 medium
	o.SetTabModel(id, "maas/grok-4.8", "thirdParty")
	o.SetTabReasoningEffort(id, "medium")
	o.SetTabModel(id, "maas/grok-4.7", "thirdParty")
	if got := str(o.tab(id), "reasoningEffort"); got != "medium" {
		t.Fatalf("preserved stored effort=%q want medium", got)
	}

	// 选定 4 档模型的 xhigh 后，新建同后端第三方标签会继承模型与思考深度
	o.SetTabModel(id, "maas/grok-4.8", "thirdParty")
	o.SetTabReasoningEffort(id, "xhigh")
	tab2 := o.CreateTab(util.NewObj("backend", "codex", "source", "thirdParty"))
	id2 := str(tab2, "id")
	if got := str(o.tab(id2), "modelOverride"); got != "maas/grok-4.8" {
		t.Fatalf("inherited model=%q want maas/grok-4.8", got)
	}
	if got := str(o.tab(id2), "reasoningEffort"); got != "xhigh" {
		t.Fatalf("inherited effort=%q want xhigh", got)
	}
}

func TestThirdPartyNativeModelPassthroughByDefault(t *testing.T) {
	o, gw := effortTestOrch(t)
	defer o.Dispose()

	wantUpdates := 0
	for _, tc := range []struct {
		backend, model string
	}{
		{"claude", "relay/claude-opus-5-5"},
		{"claude", "relay/my-opus"},
		{"codex", "relay/gpt-5"},
		{"kimi", "relay/kimi-k3"},
		{"minimax", "relay/minimax-m3.1-flash"},
	} {
		tab := o.CreateTab(util.NewObj("backend", tc.backend, "source", "thirdParty"))
		id := str(tab, "id")
		o.SetTabModel(id, tc.model, "thirdParty")
		// 同协议原生组合未手动选档时，不注入默认 bindEffort
		if got := bindEffortOf(o, id); got != "" {
			t.Fatalf("%s + %s default bindEffort=%q, want empty", tc.backend, tc.model, got)
		}
		// 跑起来后手动选 high，写入并同步绑定
		o.mu.Lock()
		o.tabBindings[id] = &tabBinding{generation: 1, model: tc.model, effort: ""}
		o.mu.Unlock()
		o.SetTabReasoningEffort(id, "high")
		wantUpdates++
		updates := gw.waitUpdates(t, wantUpdates)
		if got := bindEffortOf(o, id); got != "high" {
			t.Fatalf("%s + %s after set high: bindEffort=%q", tc.backend, tc.model, got)
		}
		if len(updates) == 0 || updates[len(updates)-1] != tc.model+"|high" {
			t.Fatalf("updates=%v want last %s|high", updates, tc.model)
		}
		// 恢复默认：清空绑定档位，UpdateTab 传空串
		o.SetTabReasoningEffort(id, nil)
		wantUpdates++
		updates = gw.waitUpdates(t, wantUpdates)
		if got := bindEffortOf(o, id); got != "" {
			t.Fatalf("%s + %s after restore: bindEffort=%q want empty", tc.backend, tc.model, got)
		}
		if last := updates[len(updates)-1]; last != tc.model+"|" {
			t.Fatalf("restore native default: last update %q want %s|", last, tc.model)
		}
	}
}
