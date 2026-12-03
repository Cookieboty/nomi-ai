package bootstrap

import (
	"context"
	"log"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"sync/atomic"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/startup"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/chatassets"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/chatbg"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/characterassets"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/island"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/mascothandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/services"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/shellhandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/migrate"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell/devviews"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell/trash"
)

func (a *bootstrapApp) initFoundation() {
	paths := hostports.DefaultPaths()
	a.userData = paths.UserData()
	if err := os.MkdirAll(a.userData, 0o700); err != nil {
		log.Fatal(err)
	}
	// LoggerService：最先创建（日志目录 = paths.logs() = userData/logs），各服务共用（deps.Root）
	a.rootLog = services.NewLogger(services.LoggerOptions{LogDir: filepath.Join(a.userData, "logs"), Packaged: hostports.IsPackaged})
	deps.Root = a.rootLog
	// log.Printf（[migrate] / [gateway] / [shell] …）也进日志文件（= 统一用 LoggerService），控制台由 rootLog 输出
	log.SetFlags(0)
	log.SetOutput(a.rootLog.StdWriter("go"))
	a.addCleanup(a.rootLog.FlushSync)
	if os.Getenv("NODE_ENV") == "development" {
		a.rootLog.SetLevel(services.DEBUG)
	}
	startPprof()
	// 低优先级启动任务 cleanup-old-logs（delay 1000）
	time.AfterFunc(time.Second, func() { a.rootLog.CleanOldLogs(7) })
	hostports.Stage("logger-ready")
	// 读登录 shell 的 PATH（不阻塞启动；探测 CLI 的异步路径会等它），读完再记住 npm 全局 bin
	// （自定义 prefix 且 shell 里没配 PATH 时也能找到已装的 CLI；稍后再跑，不和启动抢资源）
	// 同时读终端里的代理变量，开关（默认开）打开时加给 agent 子进程（cli/shellproxy.go）
	cli.ConfigureShellProxy(a.userData, nil)
	cli.ConfigureLaunchers(a.userData)
	go a.mergeLoginShellPath()
	// 这里只复制 2.0.4 文件（不碰钥匙串）；密钥迁移在桌面角色窗口出来后后台跑（secretGate）
	if res, err := migrate.RunFiles(a.userData); err != nil {
		log.Printf("[migrate] warn: %v", err)
	} else if res.Migrated && !res.Skipped { // Skipped：标记已在，res 是上次迁移读回来的结果，不是这次复制的
		log.Printf("[migrate] copied %d files from %s (chatKeys=%d, secrets pending)", res.FilesCopied, res.From, res.ChatKeysExtracted)
	}

	hostports.Stage("migrate-done")
	a.router = contract.NewRouter()

	a.bundle = shellhandlers.Install(shellhandlers.Deps{
		UserData: a.userData,
		Router:   a.router,
		OpenChat: func() {
			if a.sh != nil {
				a.sh.Show(shell.Chat)
			}
		},
		SystemLangs: hostports.SystemLanguages(),
		// = host.liveWindows（桌面角色与对话窗口；sh 在外壳建好之前为 nil）
		LiveWindows: func() int {
			if a.sh == nil {
				return 0
			}
			n := 0
			for _, k := range []shell.WindowKind{shell.Mascot, shell.Chat} {
				if a.sh.Visible(k) {
					n++
				}
			}
			return n
		},
		// = appearance.isDark（nativeTheme.shouldUseDarkColors）；外壳建好之前按浅色
		IsDark: func() bool {
			e, ok := a.sh.(shell.HostEnv)
			return ok && e.IsDarkMode()
		},
		ThemeDialogs: shellhandlers.ThemeDialogs{
			PickFile: func(title, filterName string, exts []string) (string, error) {
				d, ok := a.sh.(shell.Dialogs)
				if !ok {
					return "", nil
				}
				picked, err := d.PickFiles(title, []shell.FileFilter{{Name: filterName, Extensions: exts}})
				if err != nil || len(picked) == 0 {
					return "", err
				}
				return picked[0], nil
			},
			SaveFile: func(title, defaultName, filterName string, exts []string) (string, error) {
				d, ok := a.sh.(shell.Dialogs)
				if !ok {
					return "", nil
				}
				return d.SaveFile(title, defaultName, []shell.FileFilter{{Name: filterName, Extensions: exts}})
			},
		},
	})
	a.isl = island.New(filepath.Join(a.userData, "island.json"), mascothandlers.Platform())
	a.isl.PrimaryDisplay = func() (island.Display, bool) {
		e, ok := a.sh.(shell.HostEnv)
		if !ok {
			return island.Display{}, false
		}
		b, w, ok := e.PrimaryDisplay()
		r := func(x shell.Rect) island.Rect {
			return island.Rect{X: float64(x.X), Y: float64(x.Y), Width: float64(x.Width), Height: float64(x.Height)}
		}
		return island.Display{Bounds: r(b), WorkArea: r(w)}, ok
	}
	i18n.SetLocale(func() string { return a.bundle.Locale.Get().Locale })
	a.charSvc = newCharacterService(a.userData, os.Getenv("NOMI_RESOURCES"), builtinPackDir())
	a.personaSvc = newPersona(a.charSvc, a.router)
	a.bundle.OnLocaleChange = append(a.bundle.OnLocaleChange, func() { a.personaSvc.LocaleChanged() })
	chatBgSvc := chatbg.New(filepath.Join(a.userData, chatbg.File), filepath.Join(a.userData, "chat", "images"), chatBgPresetFile(),
		chatbg.Ports{PickFiles: func(title string, fs []chatbg.Filter) ([]string, error) {
			d, ok := a.sh.(shell.Dialogs)
			if !ok {
				return nil, nil
			}
			wf := make([]shell.FileFilter, 0, len(fs))
			for _, f := range fs {
				wf = append(wf, shell.FileFilter{Name: f.Name, Extensions: f.Extensions})
			}
			return d.PickFiles(title, wf)
		}}, func(k string) string { return i18n.T(k) }, func(st chatbg.State) { a.router.Emit("chatBg.changed", st) })
	// 角色包的远程素材（官方角色的 .riv 不随安装包发）：选了 Rive 才下载，见 characterassets
	a.assetsRoot = filepath.Join(a.userData, "character-assets")
	assetsSvc := characterassets.New(characterassets.Options{
		Root: a.assetsRoot,
		Active: func() *characterassets.ActivePack {
			p := a.charSvc.Resolved()
			if p == nil {
				return nil
			}
			return &characterassets.ActivePack{ID: p.Manifest.ID, Rive: p.Rive, Remote: p.Remote}
		},
		Publish: func(s characterassets.State) { a.router.Emit("character.assetsChanged", s) },
		Log:     deps.StdLogger{Prefix: "[character-assets]"},
	})
	a.charSvc.OnChange(assetsSvc.Refresh)
	if a.bundle.Settings.Get().Mascot.Renderer == "rive" {
		go assetsSvc.Ensure()
	}
	// 素材库：全部生成的图片（Nomi 的 image_generate、agent 生成后复制过来的），删除移到废纸篓
	a.chatAssetsLib = chatassets.New(chatassets.Deps{
		ChatRoot:  filepath.Join(a.userData, "chat"),
		TrashItem: trash.Item,
		ShowItemInFolder: func(p string) {
			hostPorts{sh: &a.sh}.ShowItemInFolder(p)
		},
		OnChanged: func() { a.router.Emit("chatAssets.changed", nil) },
		SaveFile: func(name string) string {
			home, _ := os.UserHomeDir()
			p, _ := hostPorts{sh: &a.sh}.SaveFile(context.Background(), "", filepath.Join(home, "Downloads", name), nil)
			return p
		},
	})
	a.mascotCtl = mascothandlers.Install(mascothandlers.Deps{
		Dev:        os.Getenv(devviews.Env) != "",
		ChatAssets: a.chatAssetsLib,
		Assets:     assetsSvc,
		Persona:    a.personaSvc,
		T:          func(k string) string { return i18n.T(k) },
		ChatBg:     chatBgSvc,
		Router:     a.router,
		Config:     a.bundle.Config,
		Settings:   a.bundle.Settings,
		Character:  a.charSvc,
		Island:     a.isl,
		Geometry: func() shell.Geometry {
			g, _ := a.sh.(shell.Geometry)
			return g
		},
		Quit:     func() { a.sh.Quit() },
		OpenChat: func() { a.sh.Show(shell.Chat) },
		AppName:  "Nomi",
	})
	// 桌面工具 / 工作区（授权、审计、撤销、回收站、提醒、拖入总结）
	a.home, _ = os.UserHomeDir()
	a.ports = hostPorts{sh: &a.sh}
	a.desktopSvc = desktop.CreateService(a.userData, desktop.Ports{Home: a.home, PickDirectory: func(title, button, def string) string {
		dir, _ := a.ports.PickDir(title, button, def)
		return dir
	}, ClipboardRead: a.ports.ClipboardRead, ClipboardWrite: a.ports.ClipboardWrite,
		// 系统通知（mac 开发态不在 .app 里时不可用，桌面服务退回岛 / 气泡）
		NotifySupported: func() bool {
			n, ok := a.sh.(shell.Notifications)
			return ok && n.NotifySupported()
		},
		ShowNotification: func(title, body string, onClick func()) {
			if n, ok := a.sh.(shell.Notifications); ok {
				n.ShowNotification(title, body, onClick)
			}
		}}, a.router.EmitTo)
	// = Application desktopWindows（桌面角色窗口、对话窗口、临时召回、灵动岛）；外壳建好后才有窗口
	a.desktopSvc.AttachWindows(desktopWindows(&a.sh, a.router, a.bundle.Startup, a.isl))
	desktop.Register(a.router, a.desktopSvc)
	closeComputer := wireComputer(a.router, a.userData, a.desktopSvc)
	a.addCleanup(closeComputer)
	initCheckpoints(a.router, a.userData, a.desktopSvc, a.bundle.Conversations)
	a.desktopSvc.StartReminders()
}

// builtinPackDir：NOMI_CHARACTER_PACK，否则从可执行文件 / 工作目录向上找仓库里的 characters/nomi
func builtinPackDir() string {
	if v := os.Getenv("NOMI_CHARACTER_PACK"); v != "" {
		return v
	}
	var starts []string
	if exe, err := os.Executable(); err == nil {
		starts = append(starts, filepath.Dir(exe))
	}
	if wd, err := os.Getwd(); err == nil {
		starts = append(starts, wd)
	}
	for _, d := range starts {
		for i := 0; i < 8; i++ {
			p := filepath.Join(d, "characters", "nomi")
			if _, err := os.Stat(filepath.Join(p, "manifest.json")); err == nil {
				return p
			}
			d = filepath.Dir(d)
		}
	}
	return ""
}

// processEnv：process.env 的快照（键 → 值）
func processEnv() map[string]string {
	m := map[string]string{}
	for _, kv := range os.Environ() {
		if i := strings.IndexByte(kv, '='); i > 0 {
			m[kv[:i]] = kv[i+1:]
		}
	}
	return m
}

func (a *bootstrapApp) registerShellPathHook(fn func()) {
	if fn == nil {
		return
	}
	a.shellPathMu.Lock()
	a.onShellPath = append(a.onShellPath, fn)
	ready := a.shellPathReady
	a.shellPathMu.Unlock()
	if ready {
		fn()
	}
}

func (a *bootstrapApp) notifyShellPathUpdated() {
	a.shellPathMu.Lock()
	a.shellPathReady = true
	hooks := append([]func(){}, a.onShellPath...)
	a.shellPathMu.Unlock()
	for _, fn := range hooks {
		fn()
	}
}

func (a *bootstrapApp) mergeLoginShellPath() {
	merged := false
	_, _ = cli.LoadLoginShellPath(func(added []string) {
		cli.ForgetMissingCliBins()
		log.Printf("[cli] merged login shell PATH (%d new dirs)", len(added))
		merged = true
	}, cli.LoadLoginShellPathOpts{}).Wait()
	if merged {
		a.notifyShellPathUpdated()
	}
	time.Sleep(3 * time.Second)
	if prefix := cli.DefaultCliProbe.NpmPrefix(); prefix != "" {
		cli.RememberCliDir(cli.NpmPrefixBinDir(prefix, goruntime.GOOS))
		a.notifyShellPathUpdated()
	}
}

// desktopWindows = Application 的 desktopWindows：main = 桌面角色窗口；mascotHidden = startup.showMascot 关闭；
// summon / release = 桌面角色关着时临时建出窗口（桌面工具确认框需要宿主），用完仍是关闭状态就再释放
func desktopWindows(shp *shell.Shell, router *contract.Router, st *startup.Service, isl *island.Service) *desktop.Windows {
	var summoned atomic.Bool
	sh := func() shell.Shell { return *shp }
	return &desktop.Windows{
		Main: func() bool { return sh() != nil && sh().Visible(shell.Mascot) },
		IsVisible: func() bool {
			if g, ok := sh().(interface {
				Shown(shell.WindowKind) (bool, bool)
			}); ok {
				v, _ := g.Shown(shell.Mascot)
				return v
			}
			return sh().Visible(shell.Mascot)
		},
		ShowInactive: func() { sh().Show(shell.Mascot) },
		OpenChat:     func() { revealChat(sh()) },
		OpenNotice: func(n desktop.IslandNotice) {
			openID := n.OpenID
			if openID == "" {
				openID = island.NoticeOpenID(n.Session)
			}
			if openID != "" {
				target, ref := islandNavOf(openID)
				islandOpenItem(sh(), router, target, ref)
				return
			}
			revealChat(sh())
		},
		// 工作台（对话窗口）在屏幕上（可见、没最小化）：确认请求只发给它
		ChatOpen: func() bool { return chatOnScreen(sh()) },
		// 工作台在屏幕上时只弹要你处理的与报警；你正看着的会话什么都不弹（island.ShouldShow）
		NoticeAllowed: func(n desktop.IslandNotice) bool { return islandNoticeAllowed(sh(), n) },
		MascotHidden:  func() bool { return !st.Get().ShowMascot },
		SummonMascot: func() {
			if sh().Visible(shell.Mascot) {
				sh().Show(shell.Mascot)
				return
			}
			summoned.Store(true)
			sh().Show(shell.Mascot)
		},
		ReleaseMascot: func() {
			if summoned.CompareAndSwap(true, false) && !st.Get().ShowMascot {
				sh().Destroy(shell.Mascot)
			}
		},
		Island: func(n desktop.IslandNotice) bool {
			notice := island.Notice{Kind: n.Kind, Title: n.Title, Body: n.Body, DurationMs: n.DurationMs,
				Endpoint: n.Endpoint, Status: n.Status, Session: n.Session, OpenID: n.OpenID}
			// agent 要权限：岛上「等你处理」的列表里会有这一条（带允许 / 拒绝），不再弹一条提醒。
			// 列表稍后才刷新（合并 150ms），等一下再看
			if n.Kind == "agent" && n.Status == "attention" && n.Endpoint != "" && isl.Accepts(notice, false) {
				go func() {
					time.Sleep(400 * time.Millisecond)
					if !islandListsEndpoint(isl, n.Endpoint) {
						isl.Notify(notice, false)
					}
				}()
				return true
			}
			return isl.Notify(notice, false)
		},
	}
}
