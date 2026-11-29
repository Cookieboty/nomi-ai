// Package shell 定义外壳层接口：核心只认这几个窗口 / 托盘能力，Wails v3 与 MyGo 各写一个实现即可替换。
package shell

import (
	"io/fs"
	"net/http"
	"net/url"
)

type WindowKind string

const (
	Mascot WindowKind = "mascot"
	Chat   WindowKind = "chat"
	// Island 是屏幕顶部居中的通知条（灵动岛），透明、无边框、置顶、不抢焦点
	Island WindowKind = "island"
)

// Shell 是外壳要提供给核心的最小能力集
type Shell interface {
	// Show 创建（如已销毁）并显示窗口
	Show(k WindowKind)
	// Destroy 销毁窗口及其 WebView（桌面角色隐藏、对话窗关闭都走这里，和 2.0.5 一致）
	Destroy(k WindowKind)
	Visible(k WindowKind) bool
	// TrayAvailable：托盘是否真的建起来了（Linux 没有 SNI 宿主时为 false，界面需另给入口）
	TrayAvailable() bool
	Run() error
	Quit()
}

// GlobalShortcuts：系统级快捷键（别的应用在前台时也生效；外壳实现了才有）。
// accel 用 Wails 的写法（如 "CmdOrCtrl+Shift+."）；回调在自己的 goroutine 里跑
type GlobalShortcuts interface {
	RegisterGlobalShortcut(accel string, fn func()) error
	UnregisterGlobalShortcut(accel string) error
}

// Rect 是屏幕坐标（逻辑像素）
type Rect struct{ X, Y, Width, Height int }

// WorkArea 是一个显示器的工作区
type WorkArea struct {
	Rect
	ScaleFactor float64
}

// Geometry 是桌面角色需要的窗口几何能力（可选：外壳实现了才有缩放 / 拖拽 / 位置）
type Geometry interface {
	Bounds(k WindowKind) (Rect, bool)
	SetBounds(k WindowKind, r Rect)
	SetAlwaysOnTop(k WindowKind, on bool)
	WorkAreas() []WorkArea
	// Recreate 用新 WebView 重建窗口（保留位置/大小/置顶），旧窗口在新窗口出现后销毁；
	// 用于 Rive → SVG：WebKit/WebView2 不会把 Rive 的 wasm/WebGL 内存还给系统，只能换进程。
	Recreate(k WindowKind)
}

// WindowControl：MascotWindowController 需要的其余窗口能力
type WindowControl interface {
	Resizable(k WindowKind) bool
	SetResizable(k WindowKind, on bool)
	SetPosition(k WindowKind, x, y int)
	// Shown = isVisible && !isMinimized
	Shown(k WindowKind) (visible, minimized bool)
	// SetIgnoreMouse = setIgnoreMouseEvents（ignore 时 forward；渲染进程靠 mascot.cursor 做命中，不依赖转发）
	SetIgnoreMouse(k WindowKind, ignore bool)
	// SetInputShape = setShape（Linux：可交互区域；其它平台不调用）
	SetInputShape(k WindowKind, rects []Rect)
	// CursorPosition = screen.getCursorScreenPoint（DIP）
	CursorPosition() (x, y int)
}

// MenuItem：托盘菜单项（与具体外壳无关；wailsshell 负责渲染）
type MenuItem struct {
	Label string
	// Separator：分隔线；Radio：单选项（Checked 打勾）
	Separator bool
	Radio     bool
	Checked   bool
	Disabled  bool
	Click     func()
	Submenu   []MenuItem
}

// FileFilter：文件对话框筛选条件 { Name, Extensions }
type FileFilter struct {
	Name       string
	Extensions []string
}

// Dialogs：原生文件与目录选择对话框能力
type Dialogs interface {
	PickDirectory(title, buttonLabel, defaultPath string, createDirectory bool) (string, error)
	PickFiles(title string, filters []FileFilter) ([]string, error)
	SaveFile(title, defaultPath string, filters []FileFilter) (string, error)
}

// HostEnv：系统打开、剪贴板、深浅色与主屏查询能力
type HostEnv interface {
	OpenPath(path string) string
	OpenExternal(url string) error
	ShowItemInFolder(path string)
	ClipboardText() string
	ClipboardSetText(text string) bool
	IsDarkMode() bool
	PrimaryDisplay() (bounds, work Rect, ok bool)
}

// Notifications：系统原生通知能力
type Notifications interface {
	NotifySupported() bool
	ShowNotification(title, body string, onClick func())
}

// IconWindow：支持动态设置图标的原生窗口
type IconWindow interface {
	IsDestroyed() bool
	SetIcon(pngPath string)
	SetAppDetails(appID, iconPath string, index int)
}

// AppIcons：应用 Dock / 托盘与窗口图标设置能力
type AppIcons interface {
	SetDockIcon(pngPath string)
	SetTrayIcon(pngPath string)
	IconWindows() []IconWindow
	OnWindowCreated(fn func(IconWindow))
}

// WindowFocus：应用窗口焦点查询能力
type WindowFocus interface {
	AnyFocused() bool
}

// Config：外壳初始化配置，由组合根（internal/bootstrap）组装后经外壳工厂构造实例。
type Config struct {
	Assets fs.FS
	// Fragment：新建（含重建）k 窗口时附在页面地址后的片段（WS 地址与这个窗口独有的 token，片段不发给服务器）；
	// release 在这个窗口关闭 / 销毁时调用（撤销它的 token），可为 nil
	Fragment func(k WindowKind) (frag url.Values, release func())
	// Pages：各窗口的页面路径（资产服务器上，如 /mascot/index.html）
	Pages map[WindowKind]string
	// OnFilesDropped：从系统拖到桌面角色 / 对话窗口（data-file-drop-target 元素）上的文件路径
	OnFilesDropped func(k WindowKind, paths []string)
	// MascotSize 返回桌面角色窗口初始大小（按保存的缩放，夹到主屏工作区 = maxScaleForArea）；nil 时用 330×355
	MascotSize func(work *Rect) (int, int)
	// MascotPos 返回保存的桌面角色窗口位置（config.windowPosition）；无效时按 2.0.4 放到主屏工作区右下角
	MascotPos func() (int, int)
	// ChatBounds：对话窗口这次打开用的位置大小（= restoreChatBounds，workAreas[0] 是主屏）；nil 时居中默认尺寸
	ChatBounds func(workAreas []Rect) SavedChatBounds
	// SaveChatBounds：对话窗口移动 / 缩放（防抖）与关闭时记下非最大化时的位置大小（config.chatWindowBounds）
	SaveChatBounds func(b SavedChatBounds)
	// OnWindow：窗口生命周期（"created" 新建或重建完成且原生窗口已就位 / "closed" 当前窗口关闭 /
	// "user-closed" 用户关掉了当前窗口（紧跟 closed） / "shown" show·restore / "moved" 窗口移动过）
	OnWindow func(k WindowKind, event string)
	// OnReactivate：重新激活（mac 点 Dock 图标 = app 'activate'；第二次启动 = 'second-instance'）；nil 时打开对话窗口
	OnReactivate func()
	// OnSystemThemeChanged：系统外观（深浅色）变化（= nativeTheme 'updated'）
	OnSystemThemeChanged func()
	// OnURL：收到 nomi:// 链接（macOS 的 open-url、Windows / Linux 冷启动的 argv、第二实例的 argv）；
	// 白名单与解析在内核（providerlink），这里原样转交，不记原文（链接里可能有 Key）
	OnURL func(url string)
	// OnPageMessage：页面经 Wails 消息通道发来的 nomi:* 信号（first-paint 与开发态日志除外）
	OnPageMessage func(msg string)
	// Middleware 挂在资产服务器上（chat-asset:// / character-pack:// 网关，见 assetproto）
	Middleware func(http.Handler) http.Handler
	// IslandLayout：灵动岛窗口矩形（islandWindowRect(g, g.height)，屏幕绝对坐标）与页面地址；nil/false 用占位页
	IslandLayout func() (rect Rect, page string, ok bool)
	// TrayMenu：托盘菜单（core/tray.Menu）；nil 时只有「退出」
	TrayMenu func() []MenuItem
	// OnTrayActivate：Windows 左键点托盘图标（= TrayManager onActivate：默认界面是主界面时打开主界面）
	OnTrayActivate func()
	// OnShutdown：应用退出、关窗之前（所有退出路径：托盘、⌘Q、系统注销）；在主线程上跑，须自己限时
	OnShutdown func()
}
