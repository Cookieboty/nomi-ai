package bootstrap

import (
	"encoding/json"
	"errors"
	"io/fs"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli/harness"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/character"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/island"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/assetproto"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell/devviews"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell/hostdrop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell/viewpage"
)

// islandPagePath：Wails 窗口只能加载资产服务器上的页面，
// 这里按当前几何现场生成同一份 HTML（页面自带 meta CSP）
const islandPagePath = "/__island.html"

// viewPageMiddleware：视图页面按 Go 宿主改写 CSP、插入 Wails 运行时（viewpage）
func viewPageMiddleware(assets fs.FS, next func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	page := viewpage.Middleware(assets, "/mascot/index.html", "/chat/index.html")
	return func(h http.Handler) http.Handler { return page(next(h)) }
}

// devViewsMiddleware：设置了 NOMI_DEV_VIEWS（dev.mjs）时，视图页改由 Vite 开发服务器提供（热更新）
func devViewsMiddleware(next func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	v := os.Getenv(devviews.Env)
	if v == "" {
		return next
	}
	targets, err := devviews.Parse(v)
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("[dev] views from %s", v)
	dev := devviews.Middleware(targets)
	return func(h http.Handler) http.Handler { return dev(next(h)) }
}

// 视图里内置角色包的地址：renderer 的 ./character/…（整包）、ai-chat 的 ./character/onboarding/…（引导插画，
// 对应包内 assets.onboardingDir）。frontend/build.mjs 不把它们嵌进程序，这里从内核读的同一份内置包目录提供
const (
	mascotPackPrefix     = "/mascot/character/"
	chatOnboardingPrefix = "/chat/character/onboarding/"
)

func builtinPackMiddleware(charSvc *character.Service, next func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(h http.Handler) http.Handler {
		inner := next(h)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			p := r.URL.EscapedPath()
			rel, onboarding := strings.CutPrefix(p, chatOnboardingPrefix)
			if !onboarding {
				var ok bool
				if rel, ok = strings.CutPrefix(p, mascotPackPrefix); !ok {
					inner.ServeHTTP(w, r)
					return
				}
			}
			pack := charSvc.Builtin()
			if pack == nil {
				assetproto.ServeBuiltinPack(w, r, "", rel) // 404
				return
			}
			if onboarding {
				rel = pack.OnboardingDir + "/" + rel
			}
			assetproto.ServeBuiltinPack(w, r, pack.Root, rel)
		})
	}
}

func islandPageMiddleware(isl *island.Service, next func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(h http.Handler) http.Handler {
		inner := next(h)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path != islandPagePath {
				inner.ServeHTTP(w, r)
				return
			}
			g, ok := isl.Layout()
			if !ok {
				g = island.IslandGeometry("", island.Display{}, "pill")
			}
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = w.Write([]byte(strings.Replace(island.IslandHTML(g), "</body>", islandBridge+"</body>", 1)))
		})
	}
}

// islandBridge：插在 </body> 前（页面脚本已经跑完）。页面自己用 postMessage 发 nomi:island:* 信号（island.html）；
// Wails 的 ExecJS 要等页面报 wails:runtime:ready 才执行（平时由 /wails/runtime.js 发）；岛页面的 CSP 是
// default-src 'none'，不加载运行时，这里在页面脚本（__island）就绪后自己报，否则 show 永远排在队列里
const islandBridge = `<script>(() => {
  try { (window.webkit && webkit.messageHandlers.external || window.chrome && chrome.webview).postMessage('wails:runtime:ready'); } catch (e) {}
})();</script>`

// islandListsEndpoint：等你处理的列表里有这个 agent 标签的条目
func islandListsEndpoint(isl *island.Service, endpoint string) bool {
	for _, p := range isl.Pending() {
		if p.Endpoint == endpoint && endpoint != "" {
			return true
		}
	}
	return false
}

// islandPageMessage：岛页面的 nomi:island:size:<高度> / nomi:island:act:{id, action}
func islandPageMessage(isl *island.Service, msg string) {
	if v, ok := strings.CutPrefix(msg, "nomi:island:size:"); ok {
		if h, err := strconv.ParseFloat(v, 64); err == nil {
			isl.Resized(h)
		}
		return
	}
	if v, ok := strings.CutPrefix(msg, "nomi:island:open:"); ok {
		var id string
		if json.Unmarshal([]byte(v), &id) == nil && id != "" {
			isl.OpenItem(id)
		}
		return
	}
	if v, ok := strings.CutPrefix(msg, "nomi:island:act:"); ok {
		var a struct{ ID, Action string }
		if json.Unmarshal([]byte(v), &a) != nil || a.ID == "" {
			return
		}
		// 处理要进 GIL、可能要等，不在页面消息回调里做
		go func() {
			// 每次都记（含耗时）：岛上点了没反应时，从日志看是没送到、被拒还是卡在处理里
			t0 := time.Now()
			err := isl.Act(a.ID, a.Action)
			log.Printf("[island] act %q/%s: err=%v (%s)", a.ID, a.Action, err, time.Since(t0).Round(time.Millisecond))
		}()
	}
}

// revealChat：显示并激活对话窗口。只 Show 的话，开着的对话窗口不会被提到前面（Windows），应用不在前台时也不激活（mac），
// 从灵动岛点过来看起来就是没反应
func revealChat(sh shell.Shell) {
	if r, ok := sh.(interface{ Reveal(shell.WindowKind) }); ok {
		r.Reveal(shell.Chat)
		return
	}
	sh.Show(shell.Chat)
}

// islandOpenItem：灵动岛上点「打开」/ 点某一条：激活对话窗口，先预切标签再在页面加载好后通知跳转（nav.openItemRequested）
func islandOpenItem(sh shell.Shell, router *contract.Router, target, id string) {
	if harnessOrch != nil {
		if target == "tab" && id != "" {
			if harnessOrch.HasTab(id) {
				harnessOrch.SetActiveTab(id)
			}
		} else if target == "nomi" {
			if harnessOrch.HasTab(harness.MainTabID) {
				harnessOrch.SetActiveTab(harness.MainTabID)
			}
		}
	}
	revealChat(sh)
	emit := func() { router.EmitTo("nav.openItemRequested", map[string]any{"target": target, "id": id}, "chat") }
	if l, ok := sh.(interface {
		ShowOnceLoaded(shell.WindowKind) func(func())
	}); ok {
		if after := l.ShowOnceLoaded(shell.Chat); after != nil {
			// 刚建的窗口：页面加载完还要等视图订阅上，晚一点再发
			after(func() { time.Sleep(800 * time.Millisecond); emit() })
			return
		}
	}
	emit()
}

// islandHost = IslandService 的窗口操作：显示 / 隐藏 / 释放岛窗口，点击打开对话，免打扰来自日程
func islandHost(sh shell.Shell, desktopSvc *desktop.Service, isl *island.Service) island.Host {
	execJS, _ := sh.(interface {
		ExecJS(shell.WindowKind, string)
	})
	hider, _ := sh.(interface{ Hide(shell.WindowKind) })
	updateLayout := func() {
		if execJS != nil {
			if g, ok := isl.Layout(); ok {
				b, _ := json.Marshal(g)
				execJS.ExecJS(shell.Island, "window.__island && window.__island.setLayout("+string(b)+")")
			}
		}
	}
	return island.Host{
		UpdateLayout: func(_ island.Geometry) { updateLayout() },
		// = ensureWindow（await loadURL）+ prepare / showInactive / play（页面的 show 两步合一）：
		// 新建的窗口等页面加载完再填内容，否则调用落空、岛一直是空的
		Present: func(n island.Notice) error {
			loader, ok := sh.(interface {
				ShowOnceLoaded(shell.WindowKind) func(func())
			})
			if execJS == nil || !ok {
				return errors.New("no ExecJS")
			}
			b, _ := json.Marshal(n)
			run := func() {
				updateLayout()
				execJS.ExecJS(shell.Island, "window.__island && window.__island.show("+string(b)+")")
			}
			if after := loader.ShowOnceLoaded(shell.Island); after != nil {
				after(run)
			} else {
				run()
			}
			return nil
		},
		Hide: func() {
			if hider != nil {
				hider.Hide(shell.Island)
			}
		},
		Destroy: func() { sh.Destroy(shell.Island) },
		// 等你处理的事：有的时候确保窗口在（同 Present）；清空时只告诉已经在的页面（页面收起后发 hidden）
		ShowPending: func(list []island.Pending, l island.Labels) error {
			if execJS == nil {
				return errors.New("no ExecJS")
			}
			b, _ := json.Marshal(list)
			lb, _ := json.Marshal(l)
			run := func() {
				updateLayout()
				execJS.ExecJS(shell.Island, "window.__island && window.__island.setPending("+string(b)+","+string(lb)+")")
			}
			if len(list) == 0 {
				run()
				return nil
			}
			loader, ok := sh.(interface {
				ShowOnceLoaded(shell.WindowKind) func(func())
			})
			if !ok {
				return errors.New("no ShowOnceLoaded")
			}
			if after := loader.ShowOnceLoaded(shell.Island); after != nil {
				after(run)
			} else {
				run()
			}
			return nil
		},
		Resize: func(r island.WinRect) {
			if b, ok := sh.(interface {
				SetBounds(shell.WindowKind, shell.Rect)
			}); ok {
				b.SetBounds(shell.Island, shell.Rect{X: int(r.X), Y: int(r.Y), Width: int(r.Width), Height: int(r.Height)})
			}
		},
		ActFailed: func(id string) {
			if execJS != nil {
				b, _ := json.Marshal(id)
				execJS.ExecJS(shell.Island, "window.__island && window.__island.actFailed("+string(b)+")")
			}
		},
		Labels: func() island.Labels {
			return island.Labels{Count: i18n.T("ui.mascot-theme.island-pending-count"), More: i18n.T("ui.mascot-theme.island-pending-more"),
				Close: i18n.T("ui.providers-schedule.close")}
		},
		OpenChat: func() { revealChat(sh) },
		IsQuiet:  func() bool { return desktopSvc.NotifyPolicy != nil && desktopSvc.NotifyPolicy.Quiet() },
		Warn:     func(msg string, err error) { log.Printf("[island] %s: %v", msg, err) },
	}
}

// sendHostFiles：本机文件路径交给对话页（ai-chat services/api.ts 的 nomi:host-files，按文件名配对）
// sendHostFiles：detail 是路径数组（粘贴）或 hostdrop.Entry 数组（拖放）
func sendHostFiles[T string | hostdrop.Entry](sh shell.Shell, paths []T) {
	if x, ok := sh.(interface {
		ExecJS(shell.WindowKind, string)
	}); ok {
		b, _ := json.Marshal(paths)
		x.ExecJS(shell.Chat, "window.dispatchEvent(new CustomEvent('nomi:host-files',{detail:"+string(b)+"}))")
	}
}
