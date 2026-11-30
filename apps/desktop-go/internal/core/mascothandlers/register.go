// Package mascothandlers 把桌面角色 / 角色包 / 灵动岛的契约过程挂到 Router
// （契约 mascot 域，内核与宿主两部分）。
package mascothandlers

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"math"
	"math/rand"
	"runtime"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/character"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/characterassets"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/chatassets"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/chatbg"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/chatnav"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/island"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/mascot"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/persona"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/services"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/settings"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
)

type Deps struct {
	// Dev：开发版（pnpm dev）。只有开发版能用 island.debug
	Dev       bool
	Router    *contract.Router
	Config    *services.ConfigService
	Settings  *settings.Store
	Character *character.Service
	Island    *island.Service
	// Persona / ChatBg：persona.* 与 chatBg.*（nil = UNAVAILABLE，同 need(services.x)）
	Persona *persona.Service
	ChatBg  *chatbg.Service
	// ChatAssets：素材库（chatAssets.*；nil = UNAVAILABLE）
	ChatAssets *chatassets.Library
	// Assets：当前角色包的远程素材（character.assets / ensureAssets；切到 rive 时开始准备）
	Assets *characterassets.Service
	// Geometry 返回外壳几何能力（外壳在 Install 之后才建，故用函数）；nil = 尚不可用
	Geometry func() shell.Geometry
	Quit     func()
	OpenChat func()
	// T 翻译（core.i18n.t）
	T       func(key string) string
	AppName string
}

// LocalImageDirOk：chatAssets.localImage 允许读的目录（工作区 / 授权文件夹），组合根在权限中心建好后设置；
// 没设时只认系统临时目录
var LocalImageDirOk atomic.Pointer[func(dir string) bool]

func localImageDirOk(dir string) bool {
	if f := LocalImageDirOk.Load(); f != nil {
		return (*f)(dir)
	}
	return false
}

func bad(err error) error { return &contract.Error{Code: "BAD_INPUT", Message: err.Error()} }

// Controller 持有桌面角色窗口的 mascot.Controller：窗口建好时新建并 start，
// 关闭时 dispose；重建窗口（rive → svg）同样换一个新控制器。
type Controller struct {
	mu    sync.Mutex
	d     Deps
	ctl   *mascot.Controller
	saveT *time.Timer
	// posT / lastPos：窗口移动后防抖保存 windowPosition（= setupMainWindowEvents，800ms）；关闭时立即落盘
	posT    *time.Timer
	lastPos *shell.Rect
	t0      time.Time
}

// SetRenderer 写 mascot.renderer 并广播；rive → svg 时重建桌面角色窗口，让 Rive 占的内存随旧 WebView 进程一起释放
// （svg → rive 原地动态加载即可）。
func (c *Controller) SetRenderer(next string) (string, error) {
	prev := c.d.Settings.Get().Mascot.Renderer
	if err := c.d.Settings.SetMascotRenderer(next); err != nil {
		return "", err
	}
	c.d.Router.Emit("mascot.rendererChanged", next)
	// 切到 Rive：准备远程素材（缺少或有新版本时下载；就绪前视图继续显示 SVG）
	if next == "rive" && c.d.Assets != nil {
		go c.d.Assets.Ensure()
	}
	if prev == "rive" && next == "svg" {
		if g := c.geomOnly(); g != nil {
			go g.Recreate(shell.Mascot)
		}
	}
	return next, nil
}

func (c *Controller) geomOnly() shell.Geometry {
	if c.d.Geometry == nil {
		return nil
	}
	return c.d.Geometry()
}

func (c *Controller) geom() (shell.Geometry, shell.Rect, bool) {
	g := c.geomOnly()
	if g == nil {
		return nil, shell.Rect{}, false
	}
	b, ok := g.Bounds(shell.Mascot)
	return g, b, ok
}

func (c *Controller) wc() shell.WindowControl {
	wc, _ := c.geomOnly().(shell.WindowControl)
	return wc
}

// current 返回当前控制器（窗口没建好时 nil）
func (c *Controller) current() *mascot.Controller {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.ctl
}

// WindowEvent 接外壳窗口生命周期（wailsshell.Config.OnWindow）
func (c *Controller) WindowEvent(k shell.WindowKind, event string) {
	if k != shell.Mascot {
		return
	}
	if event == "moved" {
		c.windowMoved()
		return
	}
	c.mu.Lock()
	cur := c.ctl
	switch event {
	case "created":
		c.ctl = mascot.NewController(&winAdapter{c}, &hostAdapter{c}, rand.Float64, c.hooks(), Platform())
		next := c.ctl
		c.mu.Unlock()
		if cur != nil {
			cur.Dispose()
		}
		next.Start()
		return
	case "closed":
		c.ctl = nil
		// = releaseMascotWindow：销毁前把位置落盘（防抖的保存可能还没跑）
		if c.posT != nil {
			c.posT.Stop()
			c.posT = nil
		}
		if p := c.lastPos; p != nil {
			c.lastPos = nil
			go c.savePosition(p.X, p.Y)
		}
	}
	c.mu.Unlock()
	if cur == nil {
		return
	}
	switch event {
	case "closed":
		cur.Dispose()
	case "shown":
		cur.Wake()
	}
}

// watchDisplays：Wails 没有跨平台的 display-metrics-changed，轮询工作区变化
func (c *Controller) watchDisplays() {
	var last string
	for range time.Tick(2 * time.Second) {
		g := c.geomOnly()
		if g == nil {
			continue
		}
		b, _ := json.Marshal(g.WorkAreas())
		if k := string(b); k != last {
			if last != "" {
				if ctl := c.current(); ctl != nil {
					ctl.DisplaysChanged()
				}
			}
			last = k
		}
	}
}

func (c *Controller) hooks() *mascot.ScaleHooks {
	return &mascot.ScaleHooks{
		Get: func() float64 { return c.d.Config.GetConfig().MascotScale },
		Save: func(scale float64) {
			_ = c.d.Config.UpdateConfig(map[string]any{"mascotScale": scale})
			c.mu.Lock()
			defer c.mu.Unlock()
			if c.saveT != nil {
				c.saveT.Stop()
			}
			c.saveT = time.AfterFunc(400*time.Millisecond, func() {
				if _, b, ok := c.geom(); ok {
					c.savePosition(b.X, b.Y)
				}
			})
		},
	}
}

// WindowSize 返回按保存缩放算出的桌面角色窗口大小（外壳建窗口时用）
func (c *Controller) WindowSize(work *shell.Rect) (int, int) {
	// = buildMainWindow：fitMascotScale(config.mascotScale, maxScaleForArea(primary.workArea))；工作区未知时不夹
	cap := mascot.MaxMascotScale
	if work != nil {
		cap = mascot.MaxScaleForArea(&mascot.AreaRect{X: float64(work.X), Y: float64(work.Y),
			Width: float64(work.Width), Height: float64(work.Height)})
	}
	s := mascot.MascotWindowSize(mascot.FitMascotScale(c.d.Config.GetConfig().MascotScale, cap))
	return int(s.Width), int(s.Height)
}

// windowMoved = onGeometryChange → 800ms 防抖保存 windowPosition；几何在锁外读（Bounds 要等主线程）
func (c *Controller) windowMoved() {
	_, b, ok := c.geom()
	c.mu.Lock()
	defer c.mu.Unlock()
	if ok {
		c.lastPos = &b
	}
	if c.posT != nil {
		c.posT.Stop()
	}
	c.posT = time.AfterFunc(800*time.Millisecond, func() {
		c.mu.Lock()
		p := c.lastPos
		c.mu.Unlock()
		if p != nil {
			c.savePosition(p.X, p.Y)
		}
	})
}

// savePosition = configService.set('windowPosition.x/y') + save
func (c *Controller) savePosition(x, y int) {
	_ = c.d.Config.UpdateConfig(map[string]any{"windowPosition": map[string]any{"x": x, "y": y}})
}

// WindowPosition：config.windowPosition（拖动结束时保存），供建窗时恢复
func (c *Controller) WindowPosition() (int, int) {
	p := c.d.Config.GetConfig().WindowPosition
	return p.X, p.Y
}

// winAdapter：桌面角色窗口；窗口不存在即 isDestroyed
type winAdapter struct{ c *Controller }

func (w *winAdapter) IsDestroyed() bool { _, _, ok := w.c.geom(); return !ok }
func (w *winAdapter) GetPosition() (int, int) {
	_, b, _ := w.c.geom()
	return b.X, b.Y
}
func (w *winAdapter) GetSize() (int, int) {
	_, b, _ := w.c.geom()
	return b.Width, b.Height
}
func (w *winAdapter) GetBounds() mascot.IRect {
	_, b, _ := w.c.geom()
	return mascot.IRect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
}
func (w *winAdapter) SetBounds(r mascot.IRect) {
	if g := w.c.geomOnly(); g != nil {
		g.SetBounds(shell.Mascot, shell.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height})
	}
}
func (w *winAdapter) SetPosition(x, y int) {
	if wc := w.c.wc(); wc != nil {
		wc.SetPosition(shell.Mascot, x, y)
	}
}
func (w *winAdapter) IsResizable() bool {
	if wc := w.c.wc(); wc != nil {
		return wc.Resizable(shell.Mascot)
	}
	return false
}
func (w *winAdapter) SetResizable(b bool) {
	if wc := w.c.wc(); wc != nil {
		wc.SetResizable(shell.Mascot, b)
	}
}
func (w *winAdapter) IsVisible() bool {
	if wc := w.c.wc(); wc != nil {
		v, _ := wc.Shown(shell.Mascot)
		return v
	}
	return false
}
func (w *winAdapter) IsMinimized() bool {
	if wc := w.c.wc(); wc != nil {
		_, m := wc.Shown(shell.Mascot)
		return m
	}
	return false
}
func (w *winAdapter) SetIgnoreMouseEvents(ignore bool) {
	if wc := w.c.wc(); wc != nil {
		wc.SetIgnoreMouse(shell.Mascot, ignore)
	}
}
func (w *winAdapter) SetShape(rects []mascot.IRect) {
	if wc := w.c.wc(); wc != nil {
		out := make([]shell.Rect, len(rects))
		for i, r := range rects {
			out[i] = shell.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height}
		}
		wc.SetInputShape(shell.Mascot, out)
	}
}

// hostAdapter = performance.now / setTimeout / screen / 事件总线 / logger
type hostAdapter struct{ c *Controller }

func (h *hostAdapter) Now() float64 { return float64(time.Since(h.c.t0).Nanoseconds()) / 1e6 }
func (h *hostAdapter) After(ms float64, f func()) func() {
	t := time.AfterFunc(time.Duration(ms*float64(time.Millisecond)), f)
	return func() { t.Stop() }
}
func (h *hostAdapter) Cursor() (float64, float64) {
	if wc := h.c.wc(); wc != nil {
		x, y := wc.CursorPosition()
		return float64(x), float64(y)
	}
	return 0, 0
}
func (h *hostAdapter) Displays() []mascot.Rect {
	g := h.c.geomOnly()
	if g == nil {
		return nil
	}
	var out []mascot.Rect
	for _, a := range g.WorkAreas() {
		sf := a.ScaleFactor
		out = append(out, mascot.Rect{X: float64(a.X), Y: float64(a.Y), Width: float64(a.Width), Height: float64(a.Height), ScaleFactor: &sf})
	}
	return out
}
func (h *hostAdapter) Publish(ch string, payload any) { h.c.d.Router.Emit(ch, payload) }
func (h *hostAdapter) Info(msg string, data any)      { log.Printf("[mascot] %s %v", msg, data) }
func (h *hostAdapter) Warn(msg string, data any)      { log.Printf("[mascot] warn %s %v", msg, data) }

func unavailableSvc(name string) error {
	return &contract.Error{Code: "UNAVAILABLE", Message: "Service '" + name + "' is not available"}
}

func unavailable() error {
	return &contract.Error{Code: "UNAVAILABLE", Message: "Service 'mascotController' is not available"}
}

func optFloatAny(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

func mascotNeed[In, Out any](c *Controller, f func(*mascot.Controller, In) any) func(context.Context, contract.Caller, In) (Out, error) {
	return func(_ context.Context, _ contract.Caller, in In) (Out, error) {
		var zero Out
		ctl := c.current()
		if ctl == nil {
			return zero, unavailable()
		}
		return contract.Transcode[Out](f(ctl, in))
	}
}

func mascotReport[In any](c *Controller, f func(*mascot.Controller, In)) func(context.Context, contract.Caller, In) (any, error) {
	return func(_ context.Context, _ contract.Caller, in In) (any, error) {
		if ctl := c.current(); ctl != nil {
			f(ctl, in)
		}
		return nil, nil
	}
}

func chatBgCall[In, Out any](svc *chatbg.Service, f func(s *chatbg.Service, in In, raw json.RawMessage) (chatbg.State, error)) func(context.Context, contract.Caller, In, json.RawMessage) (Out, error) {
	return func(_ context.Context, _ contract.Caller, in In, raw json.RawMessage) (Out, error) {
		var zero Out
		if svc == nil {
			return zero, unavailableSvc("chatBg")
		}
		st, err := f(svc, in, raw)
		if err != nil {
			if code := chatbg.ErrorCode(err); code != "" {
				return zero, &contract.Error{Code: code, Message: err.Error()}
			}
			return zero, err
		}
		return contract.Transcode[Out](st)
	}
}

func Install(d Deps) *Controller {
	r := d.Router
	c := &Controller{d: d, t0: time.Now()}
	go c.watchDisplays()

	// —— 渲染器设置
	contract.CallTyped(r, gen.ProcMascotGetRenderer, func(context.Context, contract.Caller, gen.MascotGetRendererInputT) (gen.MascotGetRendererOutputT, error) {
		return d.Settings.Get().Mascot.Renderer, nil
	})
	contract.CallTyped(r, gen.ProcMascotSetRenderer, func(_ context.Context, _ contract.Caller, in gen.MascotSetRendererInputT) (gen.MascotSetRendererOutputT, error) {
		next := "svg"
		if in.Renderer == "rive" {
			next = "rive"
		}
		return c.SetRenderer(next)
	})

	// —— 人设（persona.changed 由 persona.Service.OnChange 转发，见 Install 调用方）
	contract.CallTyped(r, gen.ProcPersonaGet, func(context.Context, contract.Caller, gen.PersonaGetInputT) (gen.PersonaGetOutputT, error) {
		if d.Persona == nil {
			return gen.PersonaGetOutput{}, unavailableSvc("persona")
		}
		return contract.Transcode[gen.PersonaGetOutputT](d.Persona.Get())
	})
	contract.CallTyped(r, gen.ProcPersonaSystemPrompt, func(context.Context, contract.Caller, gen.PersonaSystemPromptInputT) (gen.PersonaSystemPromptOutputT, error) {
		if d.Persona == nil {
			return "", unavailableSvc("persona")
		}
		p := d.Persona.Get()
		return persona.DefaultSystemPrompt(&p), nil
	})

	// —— 聊天主面板背景
	contract.CallTypedWithRaw(r, gen.ProcChatBgGet, chatBgCall[gen.ChatBgGetInputT, gen.ChatBgGetOutputT](d.ChatBg, func(s *chatbg.Service, _ gen.ChatBgGetInputT, _ json.RawMessage) (chatbg.State, error) {
		return s.Get(), nil
	}))
	contract.CallTypedWithRaw(r, gen.ProcChatBgSet, chatBgCall[gen.ChatBgSetInputT, gen.ChatBgSetOutputT](d.ChatBg, func(s *chatbg.Service, _ gen.ChatBgSetInputT, raw json.RawMessage) (chatbg.State, error) {
		return s.Set(raw)
	}))
	contract.CallTypedWithRaw(r, gen.ProcChatBgReset, chatBgCall[gen.ChatBgResetInputT, gen.ChatBgResetOutputT](d.ChatBg, func(s *chatbg.Service, _ gen.ChatBgResetInputT, _ json.RawMessage) (chatbg.State, error) {
		return s.Reset()
	}))
	contract.CallTypedWithRaw(r, gen.ProcChatBgPickImage, chatBgCall[gen.ChatBgPickImageInputT, gen.ChatBgPickImageOutputT](d.ChatBg, func(s *chatbg.Service, _ gen.ChatBgPickImageInputT, _ json.RawMessage) (chatbg.State, error) {
		return s.PickImage()
	}))

	// —— 素材库（全部生成的图片）
	contract.CallTyped(r, gen.ProcChatAssetsList, func(context.Context, contract.Caller, gen.ChatAssetsListInputT) (gen.ChatAssetsListOutputT, error) {
		if d.ChatAssets == nil {
			return nil, unavailableSvc("chatAssets")
		}
		out, err := contract.Transcode[gen.ChatAssetsListOutputT](d.ChatAssets.List())
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	})
	contract.CallTyped(r, gen.ProcChatAssetsRemove, func(_ context.Context, _ contract.Caller, in gen.ChatAssetsRemoveInputT) (gen.ChatAssetsRemoveOutputT, error) {
		if d.ChatAssets == nil {
			return gen.ChatAssetsRemoveOutput{}, unavailableSvc("chatAssets")
		}
		return gen.ChatAssetsRemoveOutput{Removed: contract.NonNilSlice(d.ChatAssets.Remove(in.Files))}, nil
	})
	contract.CallTyped(r, gen.ProcChatAssetsRegenerate, func(_ context.Context, _ contract.Caller, in gen.ChatAssetsRegenerateInputT) (gen.ChatAssetsRegenerateOutputT, error) {
		if d.ChatAssets == nil {
			return gen.ChatAssetsRegenerateOutput{}, unavailableSvc("chatAssets")
		}
		it, err := d.ChatAssets.Regenerate(in.File)
		if err != nil {
			return gen.ChatAssetsRegenerateOutput{}, err
		}
		return contract.Transcode[gen.ChatAssetsRegenerateOutputT](it)
	})
	contract.CallTypedWithRaw(r, gen.ProcChatAssetsUpdate, func(_ context.Context, _ contract.Caller, in gen.ChatAssetsUpdateInputT, raw json.RawMessage) (gen.ChatAssetsUpdateOutputT, error) {
		if d.ChatAssets == nil {
			return gen.ChatAssetsUpdateOutput{}, unavailableSvc("chatAssets")
		}
		var probe map[string]json.RawMessage
		_ = json.Unmarshal(raw, &probe)
		_, setTags := probe["tags"]
		it, err := d.ChatAssets.Update(in.File, chatassets.Patch{Category: in.Category, Tags: in.Tags, SetTags: setTags})
		switch {
		case errors.Is(err, chatassets.ErrUnknownAsset):
			return gen.ChatAssetsUpdateOutput{}, &contract.Error{Code: "ASSET_NOT_FOUND", Message: "no such image in the asset library"}
		case errors.Is(err, chatassets.ErrBadCategory):
			return gen.ChatAssetsUpdateOutput{}, bad(err)
		}
		if err != nil {
			return gen.ChatAssetsUpdateOutput{}, err
		}
		return contract.Transcode[gen.ChatAssetsUpdateOutputT](it)
	})
	contract.CallTyped(r, gen.ProcChatAssetsImport, func(_ context.Context, _ contract.Caller, in gen.ChatAssetsImportInputT) (gen.ChatAssetsImportOutputT, error) {
		if d.ChatAssets == nil {
			return gen.ChatAssetsImportOutput{}, unavailableSvc("chatAssets")
		}
		convID := ""
		if in.ConversationId != nil {
			convID = *in.ConversationId
		}
		it, err := d.ChatAssets.ImportImage(chatassets.ImportReq{Mime: in.Mime, Data: in.Data, ConversationID: convID})
		if err != nil {
			return gen.ChatAssetsImportOutput{}, err
		}
		return contract.Transcode[gen.ChatAssetsImportOutputT](it)
	})
	contract.CallTyped(r, gen.ProcChatAssetsLocalImage, func(_ context.Context, _ contract.Caller, in gen.ChatAssetsLocalImageInputT) (gen.ChatAssetsLocalImageOutputT, error) {
		url, err := chatassets.LocalImage(in.Src, localImageDirOk)
		if err != nil {
			return nil, nil // 不在允许的位置 / 不存在 / 不是图片：视图显示兜底
		}
		return &gen.ChatAssetsLocalImageOutput{DataUrl: url}, nil
	})
	contract.CallTyped(r, gen.ProcChatAssetsSaveAs, func(_ context.Context, _ contract.Caller, in gen.ChatAssetsSaveAsInputT) (gen.ChatAssetsSaveAsOutputT, error) {
		if d.ChatAssets == nil {
			return false, unavailableSvc("chatAssets")
		}
		return d.ChatAssets.SaveAs(in.File)
	})
	contract.CallTyped(r, gen.ProcChatAssetsReveal, func(_ context.Context, _ contract.Caller, in gen.ChatAssetsRevealInputT) (gen.ChatAssetsRevealOutputT, error) {
		if d.ChatAssets == nil {
			return false, unavailableSvc("chatAssets")
		}
		return d.ChatAssets.Reveal(in.File), nil
	})

	// —— 桌面角色窗口互动
	contract.CallTyped(r, gen.ProcMascotSetShape, mascotReport(c, func(m *mascot.Controller, in gen.MascotSetShapeInputT) {
		rects, err := contract.Transcode[[]any](in.Rects)
		if err == nil {
			m.ReportShape(rects)
		}
	}))
	contract.CallTyped(r, gen.ProcMascotSetHit, mascotReport(c, func(m *mascot.Controller, in gen.MascotSetHitInputT) {
		m.ReportHit(in.Hit)
	}))
	contract.CallTyped(r, gen.ProcMascotSetGeometry, mascotReport(c, func(m *mascot.Controller, in gen.MascotSetGeometryInputT) {
		if box, err := contract.Transcode[map[string]any](in); err == nil {
			m.ReportGeometry(box)
		}
	}))
	contract.CallTyped(r, gen.ProcMascotDragStart, mascotReport(c, func(m *mascot.Controller, in gen.MascotDragStartInputT) {
		m.BeginDrag(optFloatAny(in.ScreenX), optFloatAny(in.ScreenY))
	}))
	contract.CallTyped(r, gen.ProcMascotDragMove, mascotReport(c, func(m *mascot.Controller, in gen.MascotDragMoveInputT) {
		m.MoveDrag(in.ScreenX, in.ScreenY)
	}))
	contract.CallTyped(r, gen.ProcMascotDragEnd, mascotReport(c, func(m *mascot.Controller, _ gen.MascotDragEndInputT) {
		m.EndDrag()
	}))
	contract.CallTyped(r, gen.ProcMascotSetInteractionConfig, mascotReport(c, func(m *mascot.Controller, in gen.MascotSetInteractionConfigInputT) {
		if cfg, err := contract.Transcode[map[string]any](in); err == nil {
			m.SetConfig(cfg)
		}
	}))
	contract.CallTyped(r, gen.ProcMascotWanderNow, mascotReport(c, func(m *mascot.Controller, _ gen.MascotWanderNowInputT) {
		m.WanderNow()
	}))
	contract.CallTyped(r, gen.ProcMascotDebugSnapshot, mascotNeed[gen.MascotDebugSnapshotInputT, gen.MascotDebugSnapshotOutputT](c, func(m *mascot.Controller, _ gen.MascotDebugSnapshotInputT) any {
		return m.Snapshot()
	}))

	// —— 桌面角色大小
	contract.CallTyped(r, gen.ProcMascotScaleGet, mascotNeed[gen.MascotScaleGetInputT, gen.MascotScaleGetOutputT](c, func(m *mascot.Controller, _ gen.MascotScaleGetInputT) any {
		return m.ScaleState()
	}))
	contract.CallTyped(r, gen.ProcMascotScaleSet, mascotNeed[gen.MascotScaleSetInputT, gen.MascotScaleSetOutputT](c, func(m *mascot.Controller, in gen.MascotScaleSetInputT) any {
		return m.ScaleSet(in.Scale)
	}))
	contract.CallTyped(r, gen.ProcMascotScaleStep, mascotNeed[gen.MascotScaleStepInputT, gen.MascotScaleStepOutputT](c, func(m *mascot.Controller, in gen.MascotScaleStepInputT) any {
		var dir any
		if len(in.Dir) > 0 {
			_ = json.Unmarshal(in.Dir, &dir)
		}
		return m.ScaleStep(dir)
	}))
	contract.CallTyped(r, gen.ProcMascotScaleWheel, mascotNeed[gen.MascotScaleWheelInputT, gen.MascotScaleWheelOutputT](c, func(m *mascot.Controller, in gen.MascotScaleWheelInputT) any {
		return m.ScaleWheel(in.DeltaY, optFloatAny(in.DeltaMode))
	}))
	contract.CallTyped(r, gen.ProcMascotScaleReset, mascotNeed[gen.MascotScaleResetInputT, gen.MascotScaleResetOutputT](c, func(m *mascot.Controller, _ gen.MascotScaleResetInputT) any {
		return m.ScaleReset()
	}))

	// —— 模型名（config.modelName）
	contract.CallTyped(r, gen.ProcMascotSaveModel, func(_ context.Context, _ contract.Caller, in gen.MascotSaveModelInputT) (gen.MascotSaveModelOutputT, error) {
		return nil, d.Config.UpdateConfig(map[string]any{"modelName": in.ModelName})
	})
	contract.CallTyped(r, gen.ProcMascotGetSavedModel, func(context.Context, contract.Caller, gen.MascotGetSavedModelInputT) (gen.MascotGetSavedModelOutputT, error) {
		return d.Config.GetConfig().ModelName, nil
	})

	// —— 角色包
	contract.CallTyped(r, gen.ProcCharacterGetActivePack, func(context.Context, contract.Caller, gen.CharacterGetActivePackInputT) (gen.CharacterGetActivePackOutputT, error) {
		return contract.Transcode[gen.CharacterGetActivePackOutputT](d.Character.Active())
	})
	contract.CallTyped(r, gen.ProcCharacterAssets, func(context.Context, contract.Caller, gen.CharacterAssetsInputT) (gen.CharacterAssetsOutputT, error) {
		if d.Assets == nil {
			return gen.CharacterAssetsOutput{}, unavailableSvc("characterAssets")
		}
		return contract.Transcode[gen.CharacterAssetsOutputT](d.Assets.State())
	})
	contract.CallTyped(r, gen.ProcCharacterEnsureAssets, func(context.Context, contract.Caller, gen.CharacterEnsureAssetsInputT) (gen.CharacterEnsureAssetsOutputT, error) {
		if d.Assets == nil {
			return gen.CharacterEnsureAssetsOutput{}, unavailableSvc("characterAssets")
		}
		return contract.Transcode[gen.CharacterEnsureAssetsOutputT](d.Assets.Ensure())
	})

	// —— 灵动岛
	contract.CallTyped(r, gen.ProcIslandGet, func(context.Context, contract.Caller, gen.IslandGetInputT) (gen.IslandGetOutputT, error) {
		return contract.Transcode[gen.IslandGetOutputT](d.Island.Get())
	})
	contract.CallTyped(r, gen.ProcIslandSet, func(_ context.Context, _ contract.Caller, in gen.IslandSetInputT) (gen.IslandSetOutputT, error) {
		patch, err := contract.Transcode[map[string]any](in)
		if err != nil {
			return gen.IslandSetOutput{}, bad(err)
		}
		st, err := d.Island.Set(patch)
		if err != nil {
			return gen.IslandSetOutput{}, err
		}
		return contract.Transcode[gen.IslandSetOutputT](st)
	})
	contract.CallTyped(r, gen.ProcIslandDebug, func(_ context.Context, _ contract.Caller, raw gen.IslandDebugInputT) (gen.IslandDebugOutputT, error) {
		if !d.Dev {
			return false, &contract.Error{Code: "FORBIDDEN", Message: "island.debug is only available in dev builds"}
		}
		var in struct {
			Op     string           `json:"op"`
			Notice island.Notice    `json:"notice"`
			Items  []island.Pending `json:"items"`
		}
		if len(raw) > 0 {
			if err := json.Unmarshal(raw, &in); err != nil {
				return false, bad(err)
			}
		}
		switch in.Op {
		case "notice":
			return d.Island.Notify(in.Notice, true), nil
		case "pending":
			d.Island.DebugPending(in.Items)
		default:
			d.Island.DebugPending(nil)
		}
		return true, nil
	})
	contract.CallTyped(r, gen.ProcIslandTest, func(context.Context, contract.Caller, gen.IslandTestInputT) (gen.IslandTestOutputT, error) {
		body := "electron.common.this-is-what-an-island-notification-looks-like"
		if d.T != nil {
			body = d.T(body)
		}
		return d.Island.Test(d.AppName, body), nil
	})

	// —— 旧窗口通道
	contract.CallTyped(r, gen.ProcWindowPlatform, func(context.Context, contract.Caller, gen.WindowPlatformInputT) (gen.WindowPlatformOutputT, error) {
		return Platform(), nil
	})
	contract.CallTyped(r, gen.ProcWindowQuit, func(context.Context, contract.Caller, gen.WindowQuitInputT) (gen.WindowQuitOutputT, error) {
		if d.Quit != nil {
			go d.Quit()
		}
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcWindowOpenAiChat, func(context.Context, contract.Caller, gen.WindowOpenAiChatInputT) (gen.WindowOpenAiChatOutputT, error) {
		if d.OpenChat != nil {
			d.OpenChat()
		}
		return gen.WindowOpenAiChatOutput{Success: true}, nil
	})
	// = openProviderPanel('nav.scheduleRequested')
	contract.CallTyped(r, gen.ProcWindowOpenTaskBoard, func(context.Context, contract.Caller, gen.WindowOpenTaskBoardInputT) (gen.WindowOpenTaskBoardOutputT, error) {
		chatnav.OpenPanel(r, d.OpenChat, "nav.scheduleRequested")
		return gen.WindowOpenTaskBoardOutput{Success: true}, nil
	})
	contract.CallTyped(r, gen.ProcWindowSetAlwaysOnTop, func(_ context.Context, _ contract.Caller, in gen.WindowSetAlwaysOnTopInputT) (gen.WindowSetAlwaysOnTopOutputT, error) {
		if g := c.geomOnly(); g != nil {
			g.SetAlwaysOnTop(shell.Mascot, in.Flag)
		}
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcWindowGetPosition, func(context.Context, contract.Caller, gen.WindowGetPositionInputT) (gen.WindowGetPositionOutputT, error) {
		_, b, _ := c.geom()
		return json.Marshal([2]int{b.X, b.Y})
	})
	contract.CallTyped(r, gen.ProcWindowSetPosition, func(_ context.Context, _ contract.Caller, in gen.WindowSetPositionInputT) (gen.WindowSetPositionOutputT, error) {
		if wc := c.wc(); wc != nil {
			if _, _, ok := c.geom(); ok {
				wc.SetPosition(shell.Mascot, jsRound(in.X), jsRound(in.Y))
			}
		}
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcWindowMove, func(_ context.Context, _ contract.Caller, in gen.WindowMoveInputT) (gen.WindowMoveOutputT, error) {
		dx, dy := jsRound(in.DeltaX), jsRound(in.DeltaY)
		if dx == 0 && dy == 0 {
			return nil, nil
		}
		if wc := c.wc(); wc != nil {
			if _, b, ok := c.geom(); ok {
				wc.SetPosition(shell.Mascot, b.X+dx, b.Y+dy)
			}
		}
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcWindowGetCursorPosition, func(context.Context, contract.Caller, gen.WindowGetCursorPositionInputT) (gen.WindowGetCursorPositionOutputT, error) {
		x, y := 0, 0
		if wc := c.wc(); wc != nil {
			x, y = wc.CursorPosition()
		}
		return gen.WindowGetCursorPositionOutput{X: float64(x), Y: float64(y)}, nil
	})
	return c
}

// jsRound = Math.round（.5 向 +∞）；NaN → 0（Number(x) || 0）
func jsRound(v float64) int {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return int(math.Floor(v + 0.5))
}

// Platform = process.platform（windows → win32）
func Platform() string {
	if runtime.GOOS == "windows" {
		return "win32"
	}
	return runtime.GOOS
}
