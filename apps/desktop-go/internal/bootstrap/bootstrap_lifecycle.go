package bootstrap

import (
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/startup"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/tray"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/island"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/mousetrack"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/persona"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/assetproto"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/shellhandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
	util "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell/closepolicy"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell/hostdrop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell/viewpage"
)

func (a *bootstrapApp) runLifecycle() error {
	ctl := os.Getenv("NOMI_POC_CTL")
	ws := &contract.WSServer{Router: a.router, Origins: map[string]bool{
		"wails://localhost": true, "wails://wails": true, "http://wails.localhost": true, "wails://wails.localhost": true,
	}}
	// 截图脚本 / CI：视图也在回环 HTTP 上提供，内核接受这个来源（webviews.go，只在设置了 NOMI_POC_CTL 时生效）
	web := listenWebViews(ctl)
	if web != nil {
		ws.Origins[web.origin] = true
	}
	if err := ws.Start(); err != nil {
		log.Fatal(err)
	}

	assets, _ := fs.Sub(a.opts.Dist, "frontend/dist")
	// 每个窗口（每次新建 / 重建）一份 token，绑定窗口的界面：内核按 token 认调用方，不信页面自报的界面；
	// 窗口关闭时撤销。灵动岛页不连内核，不发 token
	frag := func(k shell.WindowKind) (url.Values, func()) {
		v := url.Values{}
		if ctl != "" {
			v.Set("ctl", ctl)
		}
		var surface string
		switch k {
		case shell.Mascot:
			surface = "mascot"
		case shell.Chat:
			surface = "chat"
		default:
			return v, nil
		}
		token, revoke := ws.Issue(surface)
		v.Set("ws", ws.URL)
		v.Set("token", token)
		return v, revoke
	}
	// 窗口生命周期：桌面角色控制器先收事件；是否退出进程由 closepolicy.DecideOnUserClose 决定
	// （closeMain=quit 时关主界面退出；关桌面角色窗口不退出，见下面的 turnOffMascot）。规则与测试在
	// internal/shell/closepolicy：那里不碰 Wails 与 package main，能单独 go test。
	var quitting atomic.Bool
	quit := func() {
		if quitting.CompareAndSwap(false, true) {
			a.sh.Quit()
		}
	}
	// 关掉桌面角色 = 收起她（与工具栏「关闭诺米」同一条路径：持久化 showMascot=false，
	// 再由 OnStartupChange 销毁窗口、必要时打开主界面）。进程、手机控制服务与正在跑的 agent 都留着。
	// 只在偏好确实还开着时写：startup.Set 每次都会触发 OnStartupChange，而那条回调会在主界面不可见时
	// 打开它；已经关过一次就不该再弹主界面。
	turnOffMascot := func() {
		if !a.bundle.Startup.Get().ShowMascot {
			return
		}
		if _, err := a.bundle.Startup.Set(map[string]any{"showMascot": false}); err != nil {
			log.Printf("[window] closing mascot window: persist showMascot=false failed: %v", err)
		}
	}
	onWindow := func(k shell.WindowKind, event string) {
		a.mascotCtl.WindowEvent(k, event)
		if event != "user-closed" || quitting.Load() {
			return
		}
		if k == shell.Mascot {
			turnOffMascot()
		}
		if closepolicy.DecideOnUserClose(k, a.bundle.Startup.Get().CloseMain) {
			quit()
		}
	}
	// 视图 = 2.0.4 的 renderer / ai-chat 包（frontend/build.mjs 构建）；灵动岛页由 islandPageMiddleware 生成
	pages := map[shell.WindowKind]string{shell.Mascot: "/mascot/index.html", shell.Chat: "/chat/index.html", shell.Island: islandPagePath}
	// 拖进对话窗口的文件：macOS / Linux 上网页拿不到 File，宿主发一次性临时地址（hostdrop）
	drops := hostdrop.New()
	// 视图资源的中间件链：应用窗口与（截图 / CI 用的）回环 HTTP 共用
	viewsMW := a.previewResources.Wrap(devViewsMiddleware(viewPageMiddleware(assets, drops.Middleware(islandPageMiddleware(a.isl, builtinPackMiddleware(a.charSvc, assetproto.Middleware(map[string]func(http.ResponseWriter, string){
		// registerChatAssetProtocol：用户图片在 userData/chat，预设在应用资源
		assetproto.ChatAssetScheme: func(w http.ResponseWriter, u string) {
			assetproto.ServeChatAsset(w, filepath.Join(a.userData, "chat"), chatBgPresetFile(), u)
		},
		// registerCharacterPackProtocol(protocol, () => this.resolved.root)
		assetproto.CharacterPackScheme: func(w http.ResponseWriter, u string) {
			assetproto.ServeCharacterPackOrAssets(w, a.charSvc.Root(), a.assetsRoot, u)
		},
	})))))))
	a.sh = a.opts.NewShell(shell.Config{Assets: assets, Fragment: frag, Pages: pages, MascotSize: a.mascotCtl.WindowSize, MascotPos: a.mascotCtl.WindowPosition, OnWindow: onWindow,
		// 退出：关窗之前等对话窗口排着的会话写入写完（最多 1.5 秒；最近没写过的立刻返回）
		OnShutdown: func() {
			a.bundle.ConversationRuntime.Close()
			if !a.bundle.ConversationWrites.WaitIdle(1500*time.Millisecond, 200*time.Millisecond) {
				log.Printf("[conversations] quit before pending writes finished")
			}
		},
		// 托盘菜单
		TrayMenu: func() []shell.MenuItem {
			return tray.Menu(tray.Deps{
				T: i18n.T, TName: i18n.TName,
				State: func() any { return a.gatewaySvc.State() },
				Select: func(ref string) {
					if err := a.gatewaySvc.SetAssignment("nomi", util.NewObj("models", util.NewObj("main", ref))); err != nil {
						log.Printf("[tray] switch model failed: %v", err)
					}
				},
				Locked: func() bool {
					id, _ := a.providerSvc.State().Get("overrideId").(string)
					return id != ""
				},
				CharacterName: func() string {
					p := a.personaSvc.Get()
					if p.ShortName != "" {
						return p.ShortName
					}
					return p.DisplayName
				},
				OpenChat:          func() { a.sh.Show(shell.Chat) },
				OpenProviderPanel: func() { shellhandlers.OpenProviderPanel(a.router, func() { a.sh.Show(shell.Chat) }, "") },
				OpenDesktopPanel: func() {
					shellhandlers.OpenProviderPanel(a.router, func() { a.sh.Show(shell.Chat) }, "nav.desktopPanelRequested")
				},
				Gesture: func(name string) { deps.AvatarGesture(hostEvents{a.router}, name) },
				// = sendMascotCommand({ type: 'open-panel', panel: 'interaction' })
				OpenInteraction: func() {
					a.router.Emit("mascot.command", map[string]any{"type": "open-panel", "panel": "interaction"})
				},
				Quit: quit,
			})
		},
		// = onActivate: raiseMainOnReactivate（默认界面是主界面时打开主界面）
		OnTrayActivate: func() {
			if a.bundle.Startup.Get().DefaultView == "main" {
				a.sh.Show(shell.Chat)
			}
		},
		// = buildAiChatWindow restoreChatBounds / setupAiChatWindowEvents saveBounds（config.chatWindowBounds）
		ChatBounds: func(areas []shell.Rect) shell.SavedChatBounds {
			var saved *shell.SavedChatBounds
			if b := a.bundle.Config.GetConfig().ChatWindowBounds; b != nil {
				saved = &shell.SavedChatBounds{Rect: shell.Rect{X: b.X, Y: b.Y, Width: b.Width, Height: b.Height}, Maximized: b.Maximized != nil && *b.Maximized}
			}
			return shell.ChatWindowBounds(saved, areas)
		},
		SaveChatBounds: func(b shell.SavedChatBounds) {
			v := map[string]any{"x": b.X, "y": b.Y, "width": b.Width, "height": b.Height}
			if b.Maximized {
				v["maximized"] = true
			}
			_ = a.bundle.Config.UpdateConfig(map[string]any{"chatWindowBounds": v})
		},
		// = app 'activate' / 'second-instance'：桌面角色没关但窗口不在就重建；默认界面是主界面时把主界面带到前台
		// （shouldRaiseMainOnReactivate），否则聚焦已有窗口
		OnReactivate: func() {
			st := a.bundle.Startup.Get()
			if st.ShowMascot && !a.sh.Visible(shell.Mascot) {
				a.sh.Show(shell.Mascot)
			}
			switch {
			case st.DefaultView == "main" || !st.ShowMascot:
				a.sh.Show(shell.Chat)
			case a.sh.Visible(shell.Chat):
				a.sh.Show(shell.Chat)
			default:
				a.sh.Show(shell.Mascot)
			}
		},
		// = ThemeService 订阅 appearance.onChange
		OnSystemThemeChanged: a.bundle.Theme.SystemChanged,
		// nomi:// 链接（open-url / argv）：交给第三方供应商链接服务（不是 provider 的它会忽略）
		OnURL: func(u string) {
			if a.providerLinks != nil {
				a.providerLinks.Receive(u)
			}
		},
		// 灵动岛页面的收起 / 点击信号（islandPageMiddleware 插入的桥）
		OnPageMessage: func(msg string) {
			// = windowGuards setWindowOpenHandler：http(s) 交给系统浏览器，其余拒绝
			if raw, ok := strings.CutPrefix(msg, viewpage.OpenExternalPrefix); ok {
				if u, err := url.Parse(raw); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
					if err := a.ports.OpenExternal(u.String()); err != nil {
						log.Printf("[shell] open external failed: %v", err)
					}
				}
				return
			}
			switch msg {
			case "nomi:clipboard-files":
				// 对话页粘贴了文件：WebKit 不给路径，从系统剪贴板读（访达 / 资源管理器里复制的文件）
				if c, ok := a.sh.(interface{ ClipboardFilePaths() []string }); ok {
					if paths := c.ClipboardFilePaths(); len(paths) > 0 {
						sendHostFiles(a.sh, paths)
					}
				}
			case "nomi:island:hidden":
				a.isl.Hidden()
			case "nomi:island:open":
				a.isl.Opened()
			case "nomi:island:dismiss":
				a.isl.Dismiss()
			default:
				islandPageMessage(a.isl, msg)
			}
		},
		OnFilesDropped: func(k shell.WindowKind, paths []string) {
			switch k {
			case shell.Mascot:
				// 拖到桌面角色：只认桌面角色窗口，只取第一个文件
				a.desktopSvc.DropFile("mascot", paths[0])
			case shell.Chat:
				// 路径交给对话页按文件名配对（ai-chat services/api.ts 的 nomi:host-files）；
				// 带上一次性临时地址，网页没收到 DOM drop 时（macOS / Linux）据此读出文件
				sendHostFiles(a.sh, drops.Add(paths))
			}
		},
		IslandLayout: func() (shell.Rect, string, bool) {
			g, ok := a.isl.Layout()
			if !ok {
				return shell.Rect{}, "", false
			}
			r := island.IslandWindowRect(g, g.Height)
			return shell.Rect{X: int(r.X), Y: int(r.Y), Width: int(r.Width), Height: int(r.Height)}, islandPagePath, true
		},
		Middleware: viewsMW,
	})
	if web != nil {
		web.serve(viewsMW(http.FileServer(http.FS(assets))))
	}

	a.shellP.AttachShell()
	// = ThemeService.syncAppearance（mac：外观跟随固定主题）
	if aHook, ok := a.sh.(interface{ SetAppearance(string) }); ok {
		a.bundle.Theme.SetAppearanceHook(aHook.SetAppearance)
	}
	// 托盘菜单随模型（网关 / 供应商锁定）、界面语言、角色变化重建
	if rt, ok := a.sh.(interface{ RebuildTray() }); ok {
		a.gatewaySvc.OnChange(rt.RebuildTray)
		a.providerSvc.OnChange(rt.RebuildTray)
		a.bundle.OnLocaleChange = append(a.bundle.OnLocaleChange, rt.RebuildTray)
		a.personaSvc.OnChange(func(persona.Persona) { rt.RebuildTray() })
	}
	a.isl.SetHost(islandHost(a.sh, a.desktopSvc, a.isl))

	if ctl != "" {
		go http.ListenAndServe(ctl, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/mark" {
				log.Printf("[poc] mascot mark %s", r.URL.Query().Get("n"))
				return
			}
			switch r.URL.Query().Get("op") {
			case "show-chat":
				a.sh.Show(shell.Chat)
			case "close-chat":
				a.sh.Destroy(shell.Chat)
			case "show-mascot":
				a.sh.Show(shell.Mascot)
			case "show-island":
				a.sh.Show(shell.Island)
			case "island-test": // = island.test（设置页「测试」）：走完整的通知管线
				a.isl.Test("Nomi", i18n.T("electron.common.this-is-what-an-island-notification-looks-like"))
			case "hide-mascot":
				a.sh.Destroy(shell.Mascot)
			case "renderer": // 测量用：等同 mascot.setRenderer（写设置 + 广播）
				if v := r.URL.Query().Get("v"); v == "svg" || v == "rive" {
					_, _ = a.mascotCtl.SetRenderer(v)
				}
			case "web-url": // 截图 / CI：给浏览器一个带本次 token 的页面地址（需 NOMI_WEB_VIEWS）
				u, err := web.pageURL(ws, r.URL.Query().Get("surface"), ctl)
				if err != nil {
					http.Error(w, err.Error(), http.StatusBadRequest)
					return
				}
				w.Write([]byte(u + "\n"))
				return
			case "quit":
				a.sh.Quit()
			}
			w.Write([]byte("ok\n"))
		}))
	}

	// 启动偏好：桌面角色按 showMascot 显示；关掉桌面角色时保证主界面可达（#55）
	showMascot := a.bundle.Startup.Get().ShowMascot
	var showMascotMu sync.Mutex
	a.bundle.OnStartupChange = append(a.bundle.OnStartupChange, func(st startup.State) {
		showMascotMu.Lock()
		changed := st.ShowMascot != showMascot
		showMascot = st.ShowMascot
		showMascotMu.Unlock()
		if !changed {
			return
		}
		if st.ShowMascot {
			a.sh.Show(shell.Mascot)
			return
		}
		a.sh.Destroy(shell.Mascot)
		if !a.sh.Visible(shell.Chat) {
			a.sh.Show(shell.Chat)
		}
	})
	if showMascot {
		a.sh.Show(shell.Mascot)
	}
	// 启动后默认界面（planStartup）：首次引导等桌面角色先出来再打开（ONBOARDING_OPEN_DELAY_MS）；defaultView=main 直接打开；
	// 桌面角色关着或没有托盘时也打开主界面，避免无界面。测量模式（NOMI_POC_CTL）不自动开，对话由 show-chat 显式打开
	if ctl == "" {
		switch {
		case a.bundle.Onboarding.ShouldAutoOpen():
			time.AfterFunc(1500*time.Millisecond, func() { a.sh.Show(shell.Chat) })
		case a.bundle.Startup.Get().DefaultView == "main", !showMascot, !a.sh.TrayAvailable():
			a.sh.Show(shell.Chat)
		}
	}
	// 桌面角色窗口的鼠标进出（mousetrack）
	if g, ok := a.sh.(shell.Geometry); ok {
		if wc, ok := a.sh.(shell.WindowControl); ok {
			go mousetrack.New(mousetrack.Deps{
				Bounds:  func() (shell.Rect, bool) { return g.Bounds(shell.Mascot) },
				Cursor:  wc.CursorPosition,
				Publish: func(ev string) { a.router.EmitTo(ev, nil, "mascot") },
			}).Run(nil)
		}
	}
	// 紧急停止的系统级快捷键（在 Run 之前注册的，启动时由外壳绑定）
	wireComputerHotkey(a.sh)
	hostports.Stage("app-run")
	return a.sh.Run()
}
