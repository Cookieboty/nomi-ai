// Package wailsshell：Shell 的 Wails v3 实现。只做窗口、托盘、系统集成；不含业务。
package wailsshell

import (
	"log"
	"math"
	"net/http"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"

	"github.com/wailsapp/wails/v3/pkg/application"
	"github.com/wailsapp/wails/v3/pkg/events"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell/viewpage"
)

// AppID：正式版与安装包一致，开发构建使用独立标识。
const AppID = hostports.AppID

type Config = shell.Config

type Wails struct {
	app  *application.App
	cfg  Config
	mu   sync.Mutex
	wins map[shell.WindowKind]*application.WebviewWindow
	tray *application.SystemTray
	// trayMenu：当前托盘菜单（重建后销毁旧的：Wails 的全局菜单项表与原生菜单项不会自己释放）
	trayMenu *application.Menu
	aot      map[shell.WindowKind]bool // SetAlwaysOnTop 记下的状态（重建时沿用）
	// 应用图标（appicon.go）：新建窗口回调、启动前排队的操作
	created []func(shell.IconWindow)
	started bool
	pending []func()
	// releases：各窗口关闭时要调的 Fragment release（撤销窗口的 token）
	releases map[*application.WebviewWindow]func()
	// loads：窗口页面还在加载时，等加载完成的回调
	loads map[*application.WebviewWindow]*pageLoad
	// deferring：macOS 启动前请求显示对话窗时，排队等待屏幕信息就绪再建窗
	deferring map[shell.WindowKind]bool
	// notes：系统通知（notify.go）
	notes *notifier
	// detached：对话标签弹出来的独立窗口（detachedwindow.go），按标签 id
	detached map[string]*application.WebviewWindow
	// browsers：内置浏览器窗口（browserwindow.go），按视图定的标签 id
	browsers     map[string]*browserWin
	browserTimer *time.Timer
}

type pageLoad struct {
	done bool
	fns  []func()
}

func New(cfg Config) *Wails {
	w := &Wails{cfg: cfg, wins: map[shell.WindowKind]*application.WebviewWindow{}, aot: map[shell.WindowKind]bool{}, loads: map[*application.WebviewWindow]*pageLoad{},
		deferring: map[shell.WindowKind]bool{}, releases: map[*application.WebviewWindow]func(){}, detached: map[string]*application.WebviewWindow{},
		browsers: map[string]*browserWin{},
		notes:    newNotifier()}
	w.app = application.New(application.Options{
		Name:     hostports.GoProductName,
		Services: w.notes.services(),
		// 退出时在关窗之前跑（等对话窗口排着的会话写入写完，见 main.go）
		OnShutdown: cfg.OnShutdown,
		// Bundled：额外提供 /wails/runtime.js（完整运行时：--wails-draggable 拖动窗口、文件拖放；viewpage 插进页面）
		// 最外层先挡浏览器标签窗口（外部网页）：它们不能请求应用页面与 /wails/runtime（见 shell.GuardBrowserWindowAssets）
		Assets: application.AssetOptions{Handler: application.BundledAssetFileServer(cfg.Assets), Middleware: assetMiddleware(cfg.Middleware)},
		// 页面首帧（renderer 入口 index.tsx 发 nomi:first-paint）：mac 上 Wails 要等 DidFinishNavigation
		// 才 Show，这里在首帧就显示（ready-to-show）；只接受顶层文档的消息，拒绝内嵌外部 iframe 伪造 nomi:* 信号
		RawMessageHandler: func(win application.Window, msg string, origin *application.OriginInfo) {
			// 浏览器标签窗口里是外部网页：主框架消息也不收（见 shell.AcceptPageMessage）
			name := ""
			if win != nil {
				name = win.Name()
			}
			if !shell.AcceptPageMessage(name, origin == nil || origin.IsMainFrame) {
				return
			}
			// 开发态（devviews → viewpage）页面转来的 console 与报错
			if rest, ok := strings.CutPrefix(msg, viewpage.LogPrefix); ok && win != nil {
				log.Printf("[view %s] %s", win.Name(), rest)
				return
			}
			// 页面发给宿主的信号（如灵动岛的 nomi:island:hidden / open，见 main.go islandPageMiddleware）
			if strings.HasPrefix(msg, "nomi:") && msg != "nomi:first-paint" {
				if cfg.OnPageMessage != nil {
					go cfg.OnPageMessage(msg)
				}
				return
			}
			if msg != "nomi:first-paint" || win == nil {
				return
			}
			hostports.Stage("first-paint " + win.Name())
			if goruntime.GOOS == "darwin" {
				application.InvokeAsync(func() { win.Show() })
			}
		},
		// 普通应用（Dock 图标、⌘Tab）
		Mac:     application.MacOptions{ActivationPolicy: application.ActivationPolicyRegular, ApplicationShouldTerminateAfterLastWindowClosed: false},
		Linux:   application.LinuxOptions{DisableQuitOnLastWindowClosed: true, ProgramName: hostports.ProgramName},
		Windows: windowsOptions(),
		// 单实例：第二次启动把已有实例带到前台；
		// 带着 nomi:// 链接（Win/Linux 经 argv 传入）的交给 OnURL（白名单在内核）
		SingleInstance: &application.SingleInstanceOptions{
			UniqueID: singleInstanceID(),
			OnSecondInstanceLaunch: func(d application.SecondInstanceData) {
				w.reactivate()
				for _, a := range d.Args {
					if cfg.OnURL != nil && len(a) > 5 && strings.EqualFold(a[:5], "nomi:") {
						go cfg.OnURL(a)
						break
					}
				}
			},
		},
	})
	w.hookStarted()
	// mac 点 Dock 图标 = app 'activate'
	w.app.Event.OnApplicationEvent(events.Mac.ApplicationShouldHandleReopen, func(*application.ApplicationEvent) {
		go w.reactivate()
	})
	// open-url（macOS）/ 冷启动 argv（Windows / Linux，Wails 发同一个事件）
	if cfg.OnURL != nil {
		w.app.Event.OnApplicationEvent(events.Common.ApplicationLaunchedWithUrl, func(e *application.ApplicationEvent) {
			if u := e.Context().URL(); len(u) > 5 && strings.EqualFold(u[:5], "nomi:") {
				go cfg.OnURL(u)
			}
		})
	}
	if cfg.OnSystemThemeChanged != nil {
		w.app.Event.OnApplicationEvent(events.Common.ThemeChanged, func(*application.ApplicationEvent) {
			go cfg.OnSystemThemeChanged()
		})
	}
	if trayHostAvailable() {
		w.setupTray()
	} else {
		log.Printf("[shell] no system tray host (StatusNotifierWatcher); running tray-less")
	}
	return w
}

// setupTray = TrayManager.start：菜单由 cfg.TrayMenu 生成（core/tray），变化时 RebuildTray；Windows 左键 = onActivate
func (w *Wails) setupTray() {
	t := w.app.SystemTray.New()
	setTrayIcon(t)
	t.SetTooltip("Nomi")
	if goruntime.GOOS == "windows" && w.cfg.OnTrayActivate != nil {
		t.OnClick(func() { go w.cfg.OnTrayActivate() })
	}
	w.tray = t
	w.RebuildTray()
}

// RebuildTray = TrayManager.rebuild（模型 / 界面语言 / 角色变化后重建菜单）
func (w *Wails) RebuildTray() {
	if w.tray == nil {
		return
	}
	var items []shell.MenuItem
	if w.cfg.TrayMenu != nil {
		items = w.cfg.TrayMenu()
	} else {
		items = []shell.MenuItem{{Label: "Quit", Click: w.Quit}}
	}
	m := w.app.NewMenu()
	fillMenu(m, items)
	w.mu.Lock()
	old := w.trayMenu
	w.trayMenu = m
	w.mu.Unlock()
	w.tray.SetMenu(m)
	if old != nil {
		application.InvokeAsync(old.Destroy)
	}
}

func fillMenu(m *application.Menu, items []shell.MenuItem) {
	for _, it := range items {
		switch {
		case it.Separator:
			m.AddSeparator()
		case len(it.Submenu) > 0:
			fillMenu(m.AddSubmenu(it.Label), it.Submenu)
		default:
			var mi *application.MenuItem
			if it.Radio {
				mi = m.AddRadio(it.Label, it.Checked)
			} else {
				mi = m.Add(it.Label)
			}
			if it.Disabled {
				mi.SetEnabled(false)
			}
			if click := it.Click; click != nil {
				mi.OnClick(func(*application.Context) { go click() })
			}
		}
	}
}

func (w *Wails) TrayAvailable() bool { return w.tray != nil }

func (w *Wails) toggle(k shell.WindowKind) {
	if w.Visible(k) {
		w.Destroy(k)
	} else {
		w.Show(k)
	}
}

// page：k 窗口这次新建用的页面地址与片段的 release
func (w *Wails) page(k shell.WindowKind) (string, func()) {
	if w.cfg.Fragment == nil {
		return w.cfg.Pages[k], nil
	}
	frag, release := w.cfg.Fragment(k)
	if len(frag) == 0 {
		return w.cfg.Pages[k], release
	}
	return w.cfg.Pages[k] + "#" + frag.Encode(), release
}

// release 撤销窗口的片段凭据（可重复调用：只有第一次生效）
func (w *Wails) release(win *application.WebviewWindow) {
	w.mu.Lock()
	fn := w.releases[win]
	delete(w.releases, win)
	w.mu.Unlock()
	if fn != nil {
		fn()
	}
}

const (
	webContentMaxReloads  = 2
	webContentReloadDelay = 3 * time.Second
)

// shouldDeferCreate：macOS 上应用启动前建对话窗只能走事后 SetBounds（placeChat），
// 可能导致 WKWebView 全尺寸内容布局异常；冷启动对话窗等 ApplicationStarted 与屏幕就绪后再建。
func shouldDeferCreate(goos string, k shell.WindowKind, started bool) bool {
	return goos == "darwin" && k == shell.Chat && !started
}

// webContentRecovery：同一窗口的 WebContent 崩溃自动重载限流器（限总次数与最小冷却间隔）。
type webContentRecovery struct {
	mu       sync.Mutex
	attempts int
	lastAt   time.Time
	now      func() time.Time
}

func (r *webContentRecovery) allow() (attempt, max int, ok bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.attempts >= webContentMaxReloads {
		return r.attempts, webContentMaxReloads, false
	}
	nowFn := r.now
	if nowFn == nil {
		nowFn = time.Now
	}
	now := nowFn()
	if !r.lastAt.IsZero() && now.Sub(r.lastAt) < webContentReloadDelay {
		return r.attempts, webContentMaxReloads, false
	}
	r.attempts++
	r.lastAt = now
	return r.attempts, webContentMaxReloads, true
}

func (w *Wails) Show(k shell.WindowKind) {
	w.mu.Lock()
	win := w.wins[k]
	if win != nil {
		w.mu.Unlock()
		win.Show()
		return
	}
	if shouldDeferCreate(goruntime.GOOS, k, w.started) || w.deferring[k] {
		first := !w.deferring[k]
		w.deferring[k] = true
		w.mu.Unlock()
		if first {
			w.whenStarted(func() {
				w.waitScreens()
				w.finishDeferred(k)
			})
		}
		return
	}
	w.mu.Unlock()
	w.create(k, nil)
}

func (w *Wails) finishDeferred(k shell.WindowKind) {
	w.mu.Lock()
	if !w.deferring[k] || w.wins[k] != nil {
		delete(w.deferring, k)
		w.mu.Unlock()
		return
	}
	delete(w.deferring, k)
	w.mu.Unlock()
	w.create(k, nil)
}

// ShowOnceLoaded：打开窗口后等页面加载完再做事：
// 页面还在加载时返回登记函数（fn 在加载完成后异步调用一次），已加载完返回 nil
func (w *Wails) ShowOnceLoaded(k shell.WindowKind) func(fn func()) {
	w.Show(k)
	w.mu.Lock()
	defer w.mu.Unlock()
	win := w.wins[k]
	pl := w.loads[win]
	if win == nil || pl == nil || pl.done {
		return nil
	}
	return func(fn func()) {
		w.mu.Lock()
		if !pl.done {
			pl.fns = append(pl.fns, fn)
			w.mu.Unlock()
			return
		}
		w.mu.Unlock()
		go fn()
	}
}

func (w *Wails) pageLoaded(win *application.WebviewWindow) {
	w.mu.Lock()
	pl := w.loads[win]
	if pl == nil || pl.done {
		w.mu.Unlock()
		return
	}
	pl.done = true
	hostports.Stage("page-loaded " + win.Name())
	fns := pl.fns
	pl.fns = nil
	w.mu.Unlock()
	for _, fn := range fns {
		go fn()
	}
}

// create 新建窗口；at 非空时先隐藏建好、挪到 at 再显示（重建用，避免先在默认位置闪一下）
func (w *Wails) create(k shell.WindowKind, at *shell.Rect) *application.WebviewWindow {
	var opts application.WebviewWindowOptions
	var place func(win *application.WebviewWindow)
	pageURL, release := w.page(k)
	switch k {
	case shell.Mascot:
		// 2.0.5 默认缩放 0.5：420×450 的一半 + 透明边距（60, 130）→ 330×355
		opts = application.WebviewWindowOptions{
			Name: "mascot", Title: hostports.GoProductName, Width: 330, Height: 355,
			Frameless: true, AlwaysOnTop: true, DisableResize: true,
			BackgroundType:   application.BackgroundTypeTransparent,
			BackgroundColour: application.RGBA{},
			Linux:            application.LinuxWindow{WindowIsTranslucent: true, WebviewGpuPolicy: application.WebviewGpuPolicyOnDemand},
			// mac/Windows 需要各自显式声明透明。Mac 上 WKWebView 只能用私有键 drawsBackground 关底色，
			// Wails v3.0.0 只在 -tags private_mac_apis 下编进去（否则是空实现 → 白底），见 macflags_darwin.go。
			// 关掉系统窗口投影：macOS 按不透明像素生成投影，气泡 / 工具栏挪动后投影不重算，会留下一圈错位的灰边
			Mac:     mascotMacWindow(true),
			Windows: application.WindowsWindow{HiddenOnTaskbar: true, BackdropType: application.None, DisableFramelessWindowDecorations: true},
			URL:     pageURL,
			// 拖文件到角色身上 → 总结（renderer useFileDropSummarize 给画布加 data-file-drop-target）
			EnableFileDrop: w.cfg.OnFilesDropped != nil,
		}
		if w.cfg.MascotSize != nil {
			opts.Width, opts.Height = w.cfg.MascotSize(nil)
		}
		// 位置与按工作区夹紧的尺寸在原生窗口出来后再定（placeMascot）：第一个窗口建在 Run 之前，这时 Wails
		// 拿不到屏幕信息；建窗选项里的 Screen + WindowXY 在 mac 上还会把坐标再除一次缩放倍数（windowSetPositionOnScreen）
		if at == nil {
			place = func(win *application.WebviewWindow) { w.placeMascot(win) }
		}
	case shell.Island:
		opts = application.WebviewWindowOptions{
			Name: "island", Title: "Nomi Island", Width: 360, Height: 72,
			Frameless: true, AlwaysOnTop: true, DisableResize: true,
			InitialPosition:  application.WindowXY,
			BackgroundType:   application.BackgroundTypeTransparent,
			BackgroundColour: application.RGBA{},
			Linux:            application.LinuxWindow{WindowIsTranslucent: true},
			// CornerTypeSquare = 真正的无边框窗口（NSWindowStyleMaskBorderless）。Wails 默认的 frameless 仍是带标题栏样式的窗口
			// （标题栏透明隐藏）：系统会把它挪到菜单栏下面、并给它圆角，刘海模式就从刘海上「掉」下来、和刘海断开
			Mac:     islandMacWindow(),
			Windows: application.WindowsWindow{HiddenOnTaskbar: true, BackdropType: application.None, DisableFramelessWindowDecorations: true},
			URL:     pageURL,
		}
		if w.cfg.IslandLayout != nil {
			if r, page, ok := w.cfg.IslandLayout(); ok {
				// 按 islandWindowRect 建窗（刘海模式顶到屏幕最上沿、无投影留白）；建好后用绝对坐标定位
				opts.Width, opts.Height, opts.URL = r.Width, r.Height, page
				at = &r
			}
		} else if sc := w.app.Screen.GetPrimary(); sc != nil {
			opts.Screen = sc
			opts.X = (sc.WorkArea.Width - opts.Width) / 2 // 相对 WorkArea 原点
			opts.Y = 8
		}
	case shell.Chat:
		// = buildAiChatWindow：默认 1120×820（小屏收缩）、最小 760×560；上次的位置大小在原生窗口出来后恢复（placeChat）
		// mac = titleBarOptions('darwin')：隐藏原生标题栏，红绿灯叠在 ai-chat 自绘的 38px 标题栏左侧
		// （Wails 的 HiddenInset 预设会加工具栏把标题区撑到约 52px，且不能设 trafficLightPosition）
		opts = application.WebviewWindowOptions{Name: "chat", Title: hostports.GoProductName, Width: 1120, Height: 820,
			MinWidth: shell.ChatMinSize.Width, MinHeight: shell.ChatMinSize.Height, URL: pageURL,
			// 拖入文件取本机路径（ai-chat 给 body 加 data-file-drop-target）
			EnableFileDrop: w.cfg.OnFilesDropped != nil,
			Mac:            application.MacWindow{TitleBar: application.MacTitleBarHidden},
			// Windows / Linux = titleBarOptions 的无边框一体化标题栏：Wails 没有 Window Controls Overlay，
			// 最小化 / 最大化 / 关闭由 ai-chat 标题栏自绘（TitleBar WindowControls），边缘缩放由 Wails 运行时处理；
			// Windows 保留无边框装饰（系统阴影、Win11 圆角、贴边分屏）
			Frameless: goruntime.GOOS != "darwin"}
		if at == nil {
			// 应用已起来（通常如此：对话窗口按需打开）：位置大小直接放进建窗选项。mac 上全尺寸内容的窗口建好后再
			// SetBounds 改大小，WKWebView 不重新布局（整页空白），所以不能事后摆
			if areas := w.primaryFirst(); len(areas) > 0 {
				b := w.chatBounds(areas)
				opts.Width, opts.Height = b.Width, b.Height
				w.initialXY(&opts, b.X, b.Y)
				if b.Maximized {
					opts.StartState = application.WindowStateMaximised
				}
			} else {
				place = w.placeChat // 启动前建的（没有托盘时的兜底窗口）：等屏幕信息出来再摆
			}
		}
	}
	opts.Permissions = mediaPolicy
	w.mu.Lock()
	if on, ok := w.aot[k]; ok {
		opts.AlwaysOnTop = on
		if k == shell.Mascot {
			opts.Mac = mascotMacWindow(on)
		}
	}
	w.mu.Unlock()
	if at != nil {
		opts.Hidden = true
	}
	hostports.Stage("window-create " + string(k))
	win := w.app.Window.NewWithOptions(opts)
	w.mu.Lock()
	w.loads[win] = &pageLoad{}
	if release != nil {
		w.releases[win] = release
	}
	w.mu.Unlock()
	// did-finish-load：各平台 WebView 的页面加载完成事件（只有本平台的会触发）
	for _, ev := range []events.WindowEventType{events.Linux.WindowLoadFinished, events.Mac.WebViewDidFinishNavigation, events.Windows.WebViewNavigationCompleted} {
		win.OnWindowEvent(ev, func(*application.WindowEvent) { w.pageLoaded(win) })
	}
	if goruntime.GOOS == "darwin" {
		var recovery webContentRecovery
		win.OnWindowEvent(events.Mac.WebViewWebContentProcessDidTerminate, func(*application.WindowEvent) {
			attempt, maxAttempts, ok := recovery.allow()
			if !ok {
				log.Printf("[shell] %s webcontent terminated; reload limit reached (%d)", k, maxAttempts)
				return
			}
			log.Printf("[shell] %s webcontent terminated; force reloading (%d/%d)", k, attempt, maxAttempts)
			// ForceReload 内部走 InvokeSync，必须在独立 goroutine 中调用避免主线程死锁
			go func() {
				if w.win(k) == win {
					win.ForceReload()
				}
			}()
		})
	}
	if w.cfg.OnFilesDropped != nil {
		win.OnWindowEvent(events.Common.WindowFilesDropped, func(e *application.WindowEvent) {
			if files := e.Context().DroppedFiles(); len(files) > 0 {
				w.cfg.OnFilesDropped(k, files)
			}
		})
	}
	// 用户点关闭 = 销毁（WebView 一起释放）
	win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
		w.mu.Lock()
		cur := w.wins[k] == win
		if cur {
			delete(w.wins, k)
		}
		delete(w.loads, win)
		w.mu.Unlock()
		// 关闭 = 销毁（Close 也走这里，含 Destroy 与重建时关旧窗口）：撤销它的 token，断开它的连接
		w.release(win)
		if cur {
			w.notify(k, "closed")
			// 用户关的（Destroy 主动销毁时 cur 为 false）。要不要退出进程由内核按 internal/shell/closepolicy 决定：
			// 关桌面角色窗口不再退出（收起桌面角色，服务与 agent 继续跑），只有主界面 + closeMain=quit 才退出
			w.notify(k, "user-closed")
		}
	})
	for _, ev := range []events.WindowEventType{events.Common.WindowShow, events.Common.WindowRestore} {
		win.OnWindowEvent(ev, func(*application.WindowEvent) { w.notify(k, "shown") })
	}
	switch k {
	case shell.Mascot:
		// = setupMainWindowEvents onGeometryChange → 防抖保存 windowPosition（mascothandlers）
		win.OnWindowEvent(events.Common.WindowDidMove, func(*application.WindowEvent) { w.notify(k, "moved") })
	case shell.Chat:
		w.trackChatBounds(win)
		// 内置浏览器窗口跟着对话窗口挪 / 缩放 / 最小化（browserwindow.go）
		w.followChatBrowser(win)
	}
	w.mu.Lock()
	w.wins[k] = win
	w.mu.Unlock()
	if at != nil {
		win.SetBounds(application.Rect{X: at.X, Y: at.Y, Width: at.Width, Height: at.Height})
	}
	w.fireCreated(win)
	win.Show()
	// 控制器（物理 / 拖拽）在 created 时读窗口位置与工作区：要等原生窗口出来、摆好位置之后再通知
	w.afterNative(win, func() {
		if place != nil {
			place(win)
		}
		if k == shell.Chat {
			placeTrafficLights(win)
		}
		if needsFirstMouse(k) {
			// mac：非激活浮窗不是活动窗口时，第一下点击也交给网页
			acceptFirstMouse(win)
		}
		w.notify(k, "created")
	})
	return win
}

// needsFirstMouse：mac 上非激活浮窗（桌面角色 / 灵动岛）不是 key window 时，
// 第一下点击也直接交给 WKWebView，避免第一下只激活面板、要点两次才响应
func needsFirstMouse(k shell.WindowKind) bool {
	return k == shell.Mascot || k == shell.Island
}

// mediaPolicy = Application.setupPermissions：只放行麦克风（语音），摄像头 / 定位 / 网页通知 / 读剪贴板一律拒绝，
// 不弹 WebView 自己的权限框（Linux 默认会放行摄像头）
var mediaPolicy = map[application.PermissionType]application.Permission{
	application.PermissionMicrophone:    application.PermissionAllow,
	application.PermissionCamera:        application.PermissionDeny,
	application.PermissionGeolocation:   application.PermissionDeny,
	application.PermissionNotifications: application.PermissionDeny,
	application.PermissionClipboardRead: application.PermissionDeny,
}

// afterNative：原生窗口已存在（Run 之前建的窗口要等应用起来，有时到首次显示）、屏幕信息已就绪后在 goroutine 里执行 fn
func (w *Wails) afterNative(win *application.WebviewWindow, f func()) {
	fn := func() {
		w.waitScreens()
		f()
	}
	w.whenStarted(func() {
		if win.NativeWindow() != nil {
			go fn()
			return
		}
		var once sync.Once
		var off func()
		off = win.OnWindowEvent(events.Common.WindowShow, func(*application.WindowEvent) {
			once.Do(func() {
				if off != nil {
					off()
				}
				go fn()
			})
		})
	})
}

// waitScreens：mac 上 Wails 在 ApplicationDidFinishLaunching 才缓存屏幕，晚于 ApplicationStarted（实测约 300ms 内）；
// 在那之前 Screen.GetAll() 为空，按空屏幕摆窗口 / 启动物理会把桌面角色放到 (0,0)。最多等 3s
func (w *Wails) waitScreens() {
	for i := 0; i < 150 && len(w.app.Screen.GetAll()) == 0; i++ {
		time.Sleep(20 * time.Millisecond)
	}
}

// primaryFirst：所有工作区，主屏排第一（= [primaryDisplay, ...others].map(d => d.workArea)）
func (w *Wails) primaryFirst() []shell.Rect {
	var out []shell.Rect
	p := w.app.Screen.GetPrimary()
	if p != nil {
		out = append(out, shell.Rect{X: p.WorkArea.X, Y: p.WorkArea.Y, Width: p.WorkArea.Width, Height: p.WorkArea.Height})
	}
	for _, s := range w.app.Screen.GetAll() {
		if p != nil && s.ID == p.ID {
			continue
		}
		out = append(out, shell.Rect{X: s.WorkArea.X, Y: s.WorkArea.Y, Width: s.WorkArea.Width, Height: s.WorkArea.Height})
	}
	return out
}

// placeMascot = buildMainWindow：尺寸按保存的缩放夹到主屏工作区，位置用保存的 windowPosition，无效时主屏右下角
func (w *Wails) placeMascot(win *application.WebviewWindow) {
	areas := w.primaryFirst()
	if len(areas) == 0 {
		return
	}
	work := areas[0]
	b := win.Bounds()
	width, height := b.Width, b.Height
	if w.cfg.MascotSize != nil {
		width, height = w.cfg.MascotSize(&work)
	}
	p := mascotInitialPos(w.cfg.MascotPos, work.Width, work.Height, width, height)
	win.SetBounds(application.Rect{X: p[0], Y: p[1], Width: width, Height: height})
}

// chatBounds = buildAiChatWindow：恢复上次的位置大小（按现在的显示器校正）与最大化，没有记录时居中默认尺寸
func (w *Wails) chatBounds(areas []shell.Rect) shell.SavedChatBounds {
	if w.cfg.ChatBounds != nil {
		return w.cfg.ChatBounds(areas)
	}
	return shell.ChatWindowBounds(nil, areas)
}

// initialXY：建窗选项里的屏幕绝对坐标。mac / Windows 不带 Screen 时按绝对坐标摆（mac 带 Screen 会把坐标再除一次
// 缩放倍数）；Linux 不带 Screen 时是相对工作区的，所以带上主屏并换成相对坐标
func (w *Wails) initialXY(opts *application.WebviewWindowOptions, x, y int) {
	opts.InitialPosition = application.WindowXY
	opts.X, opts.Y = x, y
	if goruntime.GOOS == "linux" {
		if sc := w.app.Screen.GetPrimary(); sc != nil {
			opts.Screen = sc
			opts.X, opts.Y = x-sc.WorkArea.X, y-sc.WorkArea.Y
		}
	}
}

// placeChat：启动前建的对话窗口，屏幕信息出来后再摆
func (w *Wails) placeChat(win *application.WebviewWindow) {
	areas := w.primaryFirst()
	if len(areas) == 0 {
		return
	}
	b := w.chatBounds(areas)
	win.SetBounds(application.Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height})
	if b.Maximized {
		win.Maximise()
	}
}

// trackChatBounds = setupAiChatWindowEvents：移动 / 缩放后 500ms 防抖保存，关闭时立即保存；
// 最大化时记的是最大化之前的位置大小（= getNormalBounds）。几何在事件里（goroutine 中）读好缓存，
// 关闭时窗口可能已经销毁，只存缓存，不再查询窗口
func (w *Wails) trackChatBounds(win *application.WebviewWindow) {
	if w.cfg.SaveChatBounds == nil {
		return
	}
	var mu sync.Mutex
	var last *shell.SavedChatBounds
	var timer *time.Timer
	save := func() {
		mu.Lock()
		b := last
		mu.Unlock()
		if b != nil {
			w.cfg.SaveChatBounds(*b)
		}
	}
	refresh := func() {
		if win.IsMinimised() || win.IsFullscreen() {
			return // = saveBounds：最小化 / 全屏时不记
		}
		maxed := win.IsMaximised()
		r := win.Bounds()
		mu.Lock()
		defer mu.Unlock()
		next := shell.SavedChatBounds{Maximized: maxed}
		switch {
		case !maxed && r.Width > 0 && r.Height > 0:
			next.Rect = shell.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height}
		case last != nil:
			next.Rect = last.Rect // 最大化中：沿用最大化前的位置大小
		default:
			return
		}
		last = &next
		if timer != nil {
			timer.Stop()
		}
		timer = time.AfterFunc(500*time.Millisecond, save)
	}
	for _, ev := range []events.WindowEventType{events.Common.WindowDidMove, events.Common.WindowDidResize,
		events.Common.WindowMaximise, events.Common.WindowUnMaximise} {
		win.OnWindowEvent(ev, func(*application.WindowEvent) { go refresh() })
	}
	win.OnWindowEvent(events.Common.WindowClosing, func(*application.WindowEvent) {
		mu.Lock()
		if timer != nil {
			timer.Stop()
		}
		mu.Unlock()
		go save()
	})
}

// notify 异步回调（回调里会同步读窗口状态，不能占着主线程）
func (w *Wails) notify(k shell.WindowKind, event string) {
	if w.cfg.OnWindow != nil {
		go w.cfg.OnWindow(k, event)
	}
}

func (w *Wails) Recreate(k shell.WindowKind) {
	old := w.win(k)
	if old == nil {
		return
	}
	b := old.Bounds()
	r := shell.Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}
	application.InvokeSync(func() { w.create(k, &r) })
	// 新页面画出来前旧窗口留在原地，之后再关：只有一瞬间的替换，不露空
	time.AfterFunc(700*time.Millisecond, func() {
		application.InvokeSync(func() { old.Close() })
		log.Printf("[shell] %s recreated", k)
	})
}

func (w *Wails) reactivate() {
	if w.cfg.OnReactivate != nil {
		w.cfg.OnReactivate()
		return
	}
	w.Show(shell.Chat)
}

// IsDarkMode = nativeTheme.shouldUseDarkColors（系统当前是否深色）
func (w *Wails) IsDarkMode() bool { return w.app.Env.IsDarkMode() }

// Hide 隐藏窗口但不销毁
// Reveal：显示并激活窗口（提到最前、拿到键盘焦点）。Show 对已经开着的窗口什么也不做（Windows 上不提到前面，
// mac 上应用不在前台时也不激活），从灵动岛「打开」时要用这个
func (w *Wails) Reveal(k shell.WindowKind) {
	w.Show(k)
	if win := w.win(k); win != nil {
		if win.IsMinimised() {
			win.Restore()
		}
		win.Focus()
	}
}

func (w *Wails) Hide(k shell.WindowKind) {
	if win := w.win(k); win != nil {
		win.Hide()
	}
}

func (w *Wails) Destroy(k shell.WindowKind) {
	w.mu.Lock()
	delete(w.deferring, k)
	win := w.wins[k]
	delete(w.wins, k)
	delete(w.loads, win)
	w.mu.Unlock()
	if win != nil {
		w.notify(k, "closed")
		win.Close()
		w.release(win) // 原生窗口还没出来时 Close 不发 WindowClosing
		log.Printf("[shell] %s destroyed", k)
	}
}

func (w *Wails) Visible(k shell.WindowKind) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.wins[k] != nil
}

func (w *Wails) Run() error { return w.app.Run() }
func (w *Wails) Quit()      { w.app.Quit() }

func (w *Wails) win(k shell.WindowKind) *application.WebviewWindow {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.wins[k]
}

func (w *Wails) Bounds(k shell.WindowKind) (shell.Rect, bool) {
	win := w.win(k)
	if win == nil {
		return shell.Rect{}, false
	}
	b := win.Bounds()
	return shell.Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}, true
}

func (w *Wails) SetBounds(k shell.WindowKind, r shell.Rect) {
	if win := w.win(k); win != nil {
		win.SetBounds(application.Rect{X: r.X, Y: r.Y, Width: r.Width, Height: r.Height})
	}
}

func (w *Wails) SetAlwaysOnTop(k shell.WindowKind, on bool) {
	w.mu.Lock()
	w.aot[k] = on
	w.mu.Unlock()
	if win := w.win(k); win != nil {
		win.SetAlwaysOnTop(on)
	}
}

func (w *Wails) WorkAreas() []shell.WorkArea {
	var out []shell.WorkArea
	for _, s := range w.app.Screen.GetAll() {
		a := s.WorkArea
		out = append(out, shell.WorkArea{Rect: shell.Rect{X: a.X, Y: a.Y, Width: a.Width, Height: a.Height}, ScaleFactor: float64(s.ScaleFactor)})
	}
	return out
}

// PrimaryDisplay 主屏 bounds / workArea（DIP），供灵动岛刘海检测
func (w *Wails) PrimaryDisplay() (bounds, work shell.Rect, ok bool) {
	sc := w.app.Screen.GetPrimary()
	if sc == nil {
		return bounds, work, false
	}
	b, a := sc.Bounds, sc.WorkArea
	return shell.Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}, shell.Rect{X: a.X, Y: a.Y, Width: a.Width, Height: a.Height}, true
}

func (w *Wails) Resizable(k shell.WindowKind) bool {
	if win := w.win(k); win != nil {
		return win.Resizable()
	}
	return false
}

func (w *Wails) SetResizable(k shell.WindowKind, on bool) {
	if win := w.win(k); win != nil {
		win.SetResizable(on)
	}
}

// mascotInitialPos：保存的位置在 (0, workAreaSize) 开区间内就用，
// 否则 x = 宽 - 窗宽、y = 高 - 窗高（主屏工作区右下角）。返回绝对坐标。
func mascotInitialPos(saved func() (int, int), areaW, areaH, width, height int) *[2]int {
	x, y := 0, 0
	if saved != nil {
		x, y = saved()
	}
	if x <= 0 || x >= areaW || y <= 0 || y >= areaH {
		x, y = areaW-width, areaH-height
	}
	return &[2]int{x, y}
}

func (w *Wails) SetPosition(k shell.WindowKind, x, y int) {
	if win := w.win(k); win != nil {
		win.SetPosition(x, y)
	}
}

func (w *Wails) Shown(k shell.WindowKind) (bool, bool) {
	if win := w.win(k); win != nil {
		return win.IsVisible(), win.IsMinimised()
	}
	return false, false
}

func (w *Wails) SetIgnoreMouse(k shell.WindowKind, ignore bool) {
	if win := w.win(k); win != nil {
		win.SetIgnoreMouseEvents(ignore)
	}
}

func (w *Wails) SetInputShape(k shell.WindowKind, rects []shell.Rect) {
	if win := w.win(k); win != nil {
		nativeInputShape(win, rects)
	}
}

// CursorPosition：应用起来之前（ApplicationStarted 之前）Wails 的主线程分发还没就绪，InvokeSync 会空指针崩溃
// （Linux CI 上 deb 启动偶发，mousetrack 每 100ms 一次）；这之前按光标不在任何窗口里处理
func (w *Wails) CursorPosition() (int, int) {
	w.mu.Lock()
	started := w.started
	w.mu.Unlock()
	if !started {
		return math.MinInt32, math.MinInt32
	}
	return nativeCursor(w.app)
}

var _ shell.WindowControl = (*Wails)(nil)
var _ shell.Shell = (*Wails)(nil)
var _ shell.Geometry = (*Wails)(nil)
var _ shell.Dialogs = (*Wails)(nil)
var _ shell.HostEnv = (*Wails)(nil)
var _ shell.Notifications = (*Wails)(nil)
var _ shell.AppIcons = (*Wails)(nil)
var _ shell.WindowFocus = (*Wails)(nil)

// ExecJS 在窗口页面里执行脚本（拿不到返回值）
func (w *Wails) ExecJS(k shell.WindowKind, js string) {
	if win := w.win(k); win != nil {
		win.ExecJS(js)
	}
}

// AnyFocused：任一应用窗口处于焦点（WindowFocus 接口）
func (w *Wails) AnyFocused() bool {
	w.mu.Lock()
	ws := make([]*application.WebviewWindow, 0, len(w.wins)+len(w.detached))
	for _, win := range w.wins {
		if win != nil {
			ws = append(ws, win)
		}
	}
	for _, win := range w.detached {
		ws = append(ws, win)
	}
	w.mu.Unlock()
	for _, win := range ws {
		if win.IsFocused() {
			return true
		}
	}
	return false
}

// singleInstanceID：截图脚本 / CI（NOMI_POC_CTL）用单独的单实例 ID，本机开着的 Nomi 不会把测试实例挡掉
func singleInstanceID() string {
	if os.Getenv("NOMI_POC_CTL") != "" {
		return AppID + ".ctl"
	}
	return AppID
}

// 正式版保留 Wails 的默认目录；开发版 WebView2 缓存落在自己的数据目录下。
func windowsOptions() application.WindowsOptions {
	opts := application.WindowsOptions{DisableQuitOnLastWindowClosed: true}
	if hostports.Development {
		opts.WebviewUserDataPath = filepath.Join(hostports.DefaultPaths().UserData(), "webview")
	}
	return opts
}

// assetMiddleware：浏览器标签窗口的拦截放在最外层，再接调用方的中间件
func assetMiddleware(next func(http.Handler) http.Handler) func(http.Handler) http.Handler {
	return func(h http.Handler) http.Handler {
		if next != nil {
			h = next(h)
		}
		return shell.GuardBrowserWindowAssets(h)
	}
}
