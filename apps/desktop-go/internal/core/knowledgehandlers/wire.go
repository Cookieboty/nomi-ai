package knowledgehandlers

import (
	"context"
	"path/filepath"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/connections"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/extensions"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/knowledge"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/local"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/memory"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/schedule"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/security"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
)

// asLocalDesktop：真实 DesktopAdapter 自带 say / setLocalOnly；测试用的 Noop 走 localDesktop 兜底
func asLocalDesktop(d deps.Desktop) local.LocalDesktop {
	if ld, ok := d.(local.LocalDesktop); ok {
		return ld
	}
	return localDesktop{Desktop: d}
}

// localDesktop：测试 / 无桌面服务时的兜底适配
type localDesktop struct {
	deps.Desktop
	Say_ func(string)
}

func (d localDesktop) Say(t string) {
	if d.Say_ != nil {
		d.Say_(t)
	}
}
func (d localDesktop) LocalOnly() bool { return d.Broker().LocalOnly() }
func (d localDesktop) SetLocalOnly(on bool) {
	if b, ok := d.Broker().(*deps.FakeBroker); ok {
		b.Local = on
	}
}

type WireDeps struct {
	UserData     string
	Router       *contract.Router
	T            i18n.Translate
	Desktop      deps.Desktop // main.go 传 DesktopAdapter{desktopSvc}；nil → NoopDesktop（仅测试）
	Ports        deps.Ports   // nil → NoopPorts（仅测试）
	Complete     deps.CompleteFunc
	OpenChat     func()
	Gateway      func() local.GatewayLike
	Secrets      security.SecretBox
	OpenExternal func(string) error
	// 知识库的云端供应商（向量、云端同意）：aiRuntime.listProviders / providerCredentials、desktop.providerFor('chat')
	Providers    func() []knowledge.Provider
	Credentials  func(id string) *knowledge.Credentials
	ChatProvider func() *knowledge.ChatProvider
	// 记忆同步到 AI 客户端（client.memory）；扩展的 MCP 工具确认（desktop.broker）
	MemoryFacade func() memory.Facade
	// 旧提醒列表（任务页只读并入）；缺省不列
	LegacyReminders func() []tasks.LegacyReminder
	Confirm         extensions.ConfirmBroker
}

type Bundle struct {
	KB    *knowledge.Service
	Mem   *memory.Service
	Sched *schedule.Service
	Local *local.Service
	Hub   *local.Hub
	Ext   *extensions.Service
	Tasks *tasks.Service
	Conns *connections.Service
	N     int
	// ApplyWorktree：main 在编排器 / 桌面服务就绪后接上（tasks.applyWorktree）
	ApplyWorktree func(iso tasks.CliIsolation, files []string, title string) tasks.WorktreeApply
	// AbortChatReq / ResolveWorkspace：main 在聊天路由与桌面服务就绪后接上（tasks.handoffFromChat）
	AbortChatReq     func(reqID string)
	ResolveWorkspace func(projectID any) (cwd string, paths []string)
	// ManagedHandoff：main 在会话运行时就绪后接上（托管会话里发后台任务由内核写记录）
	ManagedHandoff ManagedHandoffFunc

	kbMu        sync.Mutex
	kbListeners map[int]func()
	kbSeq       int
}

// OnKBChanged：内核内部监听知识库变化（kb.changed；持续任务的 app 事件源）。
// 回调在新 goroutine 上调用（发事件的地方可能持着知识库的锁）；返回取消函数
func (b *Bundle) OnKBChanged(fn func()) func() {
	b.kbMu.Lock()
	defer b.kbMu.Unlock()
	if b.kbListeners == nil {
		b.kbListeners = map[int]func(){}
	}
	b.kbSeq++
	id := b.kbSeq
	b.kbListeners[id] = fn
	return func() {
		b.kbMu.Lock()
		delete(b.kbListeners, id)
		b.kbMu.Unlock()
	}
}

func (b *Bundle) kbChanged() {
	b.kbMu.Lock()
	fns := make([]func(), 0, len(b.kbListeners))
	for _, fn := range b.kbListeners {
		fns = append(fns, fn)
	}
	b.kbMu.Unlock()
	for _, fn := range fns {
		go fn()
	}
}

// Wire：装配这些服务；返回后调用 Start 开启后台任务。
func Wire(d WireDeps) *Bundle {
	if d.Desktop == nil {
		d.Desktop = &deps.NoopDesktop{}
	}
	if d.Ports == nil {
		d.Ports = &deps.NoopPorts{}
	}
	if d.Complete == nil {
		d.Complete = deps.UnavailableComplete
	}
	if d.T == nil {
		d.T = i18n.Identity
	}
	ud := func(p ...string) string { return filepath.Join(append([]string{d.UserData}, p...)...) }
	ev := deps.EventsFunc(d.Router.Emit)
	extensions.SetTranslator(d.T)
	local.SetTranslator(d.T)
	b := &Bundle{}
	kbEv := deps.EventsFunc(func(event string, payload any) {
		d.Router.Emit(event, payload)
		if event == "kb.changed" {
			b.kbChanged()
		}
	})
	b.KB = knowledge.New(knowledge.Deps{Root: ud("knowledge"), Logger: deps.StdLogger{Prefix: "[kb]"}, Desktop: d.Desktop, Complete: d.Complete, Ports: d.Ports, Events: kbEv, T: d.T,
		ListProviders: d.Providers, Credentials: d.Credentials, ChatProvider: d.ChatProvider})
	b.Mem = memory.New(memory.Deps{Root: ud("memory"), Logger: deps.StdLogger{Prefix: "[mem]"}, Desktop: d.Desktop, Complete: d.Complete, Ports: d.Ports, Events: ev, T: d.T,
		Facade: d.MemoryFacade,
		Embed: func(ctx context.Context, texts []string) ([][]float32, error) {
			return b.KB.EmbedTexts(ctx, texts), nil
		}})
	b.Sched = schedule.New(schedule.Deps{Root: ud("schedule"), Logger: deps.StdLogger{Prefix: "[sched]"}, Desktop: d.Desktop, Complete: d.Complete, Ports: d.Ports, Events: ev, T: d.T, OpenChat: d.OpenChat,
		Memory: func(ctx context.Context, q string) (string, error) { return b.Mem.Context(ctx, q).Text, nil }})
	b.Ext = extensions.New(extensions.Deps{Root: ud("extensions"), SkillsRoot: ud("skills"), Logger: deps.StdLogger{Prefix: "[ext]"}, Desktop: d.Desktop, Ports: d.Ports, Events: ev, Secrets: d.Secrets, Confirm: d.Confirm, OpenExternal: d.OpenExternal})
	b.Hub = local.NewHub(local.HubDeps{Root: ud("local"), UserData: d.UserData, Desktop: d.Desktop, Ports: d.Ports, Events: ev})
	b.Local = local.New(local.Deps{Root: ud("local"), Desktop: asLocalDesktop(d.Desktop), Gateway: d.Gateway, Events: ev})
	notifyTask := func(taskID, title, text string) {
		openID := ""
		if taskID != "" {
			openID = "task\x1f" + taskID
		}
		// 提醒与持续任务的产出是你要求的通知：按「报警」类处理，工作台在屏幕上时也弹（island.ShouldShow）
		d.Desktop.Notify(deps.Notice{Kind: "reminder", Status: "attention", Title: title, Text: text, Body: text, OpenID: openID})
	}
	b.Tasks = tasks.NewService(tasks.ServiceDeps{Root: ud("tasks"), Log: deps.StdLogger{Prefix: "[tasks]"}, Emit: d.Router.Emit, T: d.T,
		Notify:     func(title, text string) { notifyTask("", title, text) },
		NotifyTask: notifyTask,
		LegacyReminders: d.LegacyReminders,
		QuietUntil: func() *int64 {
			if !b.Sched.IsQuiet() {
				return nil
			}
			v := schedule.QuietEndsAt(b.Sched.Settings().Quiet, time.Now().UnixMilli())
			return &v
		},
		LegacySched: func() []tasks.LegacySchedTask {
			out := []tasks.LegacySchedTask{}
			for _, t := range b.Sched.Tasks() {
				out = append(out, tasks.LegacySchedTask{ID: t.ID, Name: t.Name, Enabled: t.Enabled, NextRunAt: t.NextRunAt, Repeat: t.Repeat, LastStatus: t.LastStatus})
			}
			return out
		}})
	b.Conns = connections.New(connections.Deps{File: ud("connections.json"), Secrets: d.Secrets, Emit: d.Router.Emit})
	b.N = Install(d.Router, Services{
		Conns: func() *connections.Service { return b.Conns },
		Tasks: func() *tasks.Service { return b.Tasks },
		ApplyWorktree: func(iso tasks.CliIsolation, files []string, title string) tasks.WorktreeApply {
			if b.ApplyWorktree == nil {
				return tasks.WorktreeApply{Applied: []string{}, Skipped: []string{}, Conflicted: []string{}, Denied: append([]string{}, files...)}
			}
			return b.ApplyWorktree(iso, files, title)
		},
		AbortChatReq: func(reqID string) {
			if b.AbortChatReq != nil {
				b.AbortChatReq(reqID)
			}
		},
		ResolveWorkspace: func(projectID any) (string, []string) {
			if b.ResolveWorkspace != nil {
				return b.ResolveWorkspace(projectID)
			}
			return "", nil
		},
		ManagedHandoff: func(convID, messageID, userGoal, replyText string, create func() (string, error)) (string, bool, bool, error) {
			if b.ManagedHandoff == nil {
				return "", false, false, nil
			}
			return b.ManagedHandoff(convID, messageID, userGoal, replyText, create)
		},
		KB: func() *knowledge.Service { return b.KB }, Mem: func() *memory.Service { return b.Mem },
		Sched: func() *schedule.Service { return b.Sched }, Local: func() *local.Service { return b.Local },
		Hub: func() *local.Hub { return b.Hub }, Ext: func() *extensions.Service { return b.Ext },
	})
	return b
}

func (b *Bundle) Start() {
	b.KB.Start()
	b.Mem.Start()
	b.Sched.Start()
	b.Tasks.Start()
	b.Ext.Start()
	go b.Local.AutoStart()
}

func (b *Bundle) Stop() {
	b.Tasks.Stop()
	b.Sched.Stop()
	b.Mem.Flush()
	b.KB.Dispose()
	b.Ext.Dispose()
	b.Local.Stop()
}
