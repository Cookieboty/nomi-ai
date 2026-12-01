// Nomi 桌面应用（Go 内核 + Wails v3 外壳），视图是 packages/renderer 与 packages/ai-chat 的构建产物。
// 说明见 README.md 与 docs/development/architecture.md。
//
//	NOMI_POC_CTL=127.0.0.1:PORT：测量 / CI 用的控制口（/ctl?op=show-chat|close-chat|hide-mascot|show-mascot|island-test|renderer&v=svg|rive|quit）。
//	NOMI_USER_DATA / NOMI_APP_DATA：覆盖正式版 userData / appData 根（测试与迁移用）。
//	NOMI_DEV_USER_DATA / NOMI_DEV_APP_DATA：nomi_dev 构建专用覆盖，不继承正式版路径。
//	NOMI_DEV_VIEWS：开发态视图改由 Vite 开发服务器提供（pnpm dev:go 设置，见 internal/shell/devviews）。
//	NOMI_PPROF=127.0.0.1:PORT：在回环地址提供 /debug/pprof/（排查内存 / CPU，见 pprof.go）。
package bootstrap

import (
	"errors"
	"io/fs"
	"os"
	"sync"
	"sync/atomic"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/tools"
	aiproviders "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/providers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/runtime/aifacade"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/runtime/airouter"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/sdk/facade"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/chatassets"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/character"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/island"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/companion/persona"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/knowledgehandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/mascothandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/mediahandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/gwstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/providerlink"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/services"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/shellhandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/desktop/parse"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/workspace/resourcepreview"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
)

// Options 注入只读前端资源与具体外壳构造工厂，隔离 Wails 框架依赖。
type Options struct {
	Dist     fs.FS
	NewShell func(shell.Config) shell.Shell
}

type bootstrapApp struct {
	opts     Options
	cleanups []func()

	userData   string
	home       string
	assetsRoot string
	rootLog    *services.LoggerService
	router     *contract.Router
	sh         shell.Shell
	ports      hostPorts

	bundle        *shellhandlers.Bundle
	isl           *island.Service
	charSvc       *character.Service
	personaSvc    *persona.Service
	chatAssetsLib *chatassets.Library
	mascotCtl     *mascothandlers.Controller
	desktopSvc    *desktop.Service

	chatFacadeRef atomic.Pointer[facade.Chat]
	gatewaySvc    *gwstore.Service
	aiFacade      *aifacade.Facade
	b8            *knowledgehandlers.Bundle
	providerSvc   *aiproviders.Service
	toolRegistry  *tools.InMemory
	chatHandlers  *airouter.Handlers
	providerLinks *providerlink.Service

	shellP           *shellProcs
	previewResources *resourcepreview.Service

	shellPathMu    sync.Mutex
	shellPathReady bool
	onShellPath    []func()
}

func (a *bootstrapApp) addCleanup(fn func()) {
	if fn != nil {
		a.cleanups = append(a.cleanups, fn)
	}
}

func (a *bootstrapApp) runCleanups() {
	for i := len(a.cleanups) - 1; i >= 0; i-- {
		a.cleanups[i]()
	}
}

// aiGateway 返回当前网关实例，未初始化时返回 nil 接口值（供知识库与语音延迟绑定）。
func (a *bootstrapApp) aiGateway() mediahandlers.GatewayLike {
	if a.gatewaySvc == nil {
		return nil
	}
	return a.gatewaySvc
}

// Run 完成应用内核、契约服务与各域编排器装配，并启动桌面事件循环。
func Run(opts Options) error {
	if opts.NewShell == nil {
		return errors.New("bootstrap: Options.NewShell is required")
	}
	hostports.Stage("main-enter")
	// 文档解析子进程：同一可执行文件以 NOMI_PARSE_WORKER=1 拉起
	if parse.IsWorker() {
		parse.WorkerMain()
		return nil
	}
	// agent 拉起的桌面操作 MCP 桥接（--computer-mcp）：只转发 stdio，不起界面
	if runComputerBridge() {
		return nil
	}
	// agent 拉起的记忆与知识库 MCP 桥接（--context-mcp）：只转发 stdio，不起界面
	if runContextBridge() {
		return nil
	}
	useMemoryKeyringForTests()
	if exe, err := os.Executable(); err == nil {
		parse.EnableWorker(exe)
	}
	isolateDevelopmentCLIEnvironment()

	app := &bootstrapApp{opts: opts}
	defer app.runCleanups()

	app.initFoundation()
	app.initDomains()
	app.initHandlers()
	return app.runLifecycle()
}
