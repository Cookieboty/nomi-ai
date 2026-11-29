package harness

// agent 的桌面操作（Computer Use）MCP：Nomi 以 stdio MCP 服务器的形式注入（core/computer/mcpserve），
// agent 启动 `<Nomi 可执行文件> --computer-mcp <token 文件>`。token 文件在 <Root>/computer-mcp 里，
// 系统沙箱只放行读这个标签自己的那一个文件（sandbox.go）：别的标签（如计划模式只读的）读不到它的 token。
// 没装 agent-desktop、或用户关了「允许 agent 使用」时不注入。

import (
	"encoding/json"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// ComputerMcpDir：<Root> 下放 token 文件的目录名
const ComputerMcpDir = "computer-mcp"

// ContextMcpDir：<Root> 下放上下文 MCP（记忆 / 知识库）token 文件的目录名
const ContextMcpDir = "context-mcp"

// McpLaunch：一个 stdio MCP 服务器；File 是它要读的 token 文件（沙箱单独放行）
type McpLaunch struct {
	Name    string
	Command string
	Args    []string
	File    string
}

func tabMcpLabel(tab *util.Obj) string {
	backend := str(tab, "backend")
	label := builtin.DisplayName(backend)
	if label == "" {
		label = backend
	}
	return label
}

// computerMcp：这个标签要注入的桌面操作 MCP（nil = 不注入）。计划模式只给读界面的工具
func (o *Orchestrator) computerMcp(tab *util.Obj) *McpLaunch {
	if o.d.ComputerMcp == nil {
		return nil
	}
	return o.d.ComputerMcp(str(tab, "id"), tabMcpLabel(tab), str(tab, "permissionMode") == "plan")
}

// contextMcp：这个标签要注入的记忆/知识库 MCP（nil = 不注入）；交互专属后端不注入
func (o *Orchestrator) contextMcp(tab *util.Obj) *McpLaunch {
	if o.d.ContextMcp == nil || builtin.InteractiveOnly(str(tab, "backend")) {
		return nil
	}
	return o.d.ContextMcp(str(tab, "id"), tabMcpLabel(tab), str(tab, "permissionMode") == "plan")
}

// mcpLaunches：收集当前标签需要注入的所有 stdio MCP 服务器
func (o *Orchestrator) mcpLaunches(tab *util.Obj) []*McpLaunch {
	var out []*McpLaunch
	if m := o.computerMcp(tab); m != nil {
		out = append(out, m)
	}
	if m := o.contextMcp(tab); m != nil {
		out = append(out, m)
	}
	return out
}

// computerMcpFiles：这个标签的沙箱要放行读取的 token 文件（没有注入时为空）
func (o *Orchestrator) computerMcpFiles(tab *util.Obj) []string {
	var files []string
	for _, m := range o.mcpLaunches(tab) {
		if m.File != "" {
			files = append(files, m.File)
		}
	}
	return files
}

// claudeComputerArgs：--mcp-config 加上全部服务器，并预先放行各自工具（确认在 Nomi 里做，不让 Claude Code 再问一遍）
func (o *Orchestrator) claudeComputerArgs(tab *util.Obj) []string {
	ms := o.mcpLaunches(tab)
	if len(ms) == 0 {
		return nil
	}
	servers := make(map[string]any, len(ms))
	for _, m := range ms {
		servers[m.Name] = map[string]any{"type": "stdio", "command": m.Command, "args": m.Args}
	}
	cfg, _ := json.Marshal(map[string]any{"mcpServers": servers})
	args := make([]string, 0, 2+2*len(ms))
	args = append(args, "--mcp-config", string(cfg))
	for _, m := range ms {
		args = append(args, "--allowedTools", "mcp__"+m.Name)
	}
	return args
}

// codexComputerArgs：-c mcp_servers.<名字>.*（TOML 值用 JSON 字面量：字符串与数组的写法两边一致）。
// 用户确认最长等 120 秒，工具超时放宽到 600 秒
func (o *Orchestrator) codexComputerArgs(tab *util.Obj) []string {
	ms := o.mcpLaunches(tab)
	if len(ms) == 0 {
		return nil
	}
	out := make([]string, 0, 8*len(ms))
	for _, m := range ms {
		cmd, _ := json.Marshal(m.Command)
		args, _ := json.Marshal(m.Args)
		k := "mcp_servers." + m.Name + "."
		out = append(out,
			"-c", k+"command="+string(cmd),
			"-c", k+"args="+string(args),
			"-c", k+"startup_timeout_sec=20",
			"-c", k+"tool_timeout_sec=600",
		)
	}
	return out
}

// acpComputerServers：ACP session/new 的 mcpServers（stdio：name / command / args / env）
func (o *Orchestrator) acpComputerServers(tab *util.Obj) []any {
	ms := o.mcpLaunches(tab)
	if len(ms) == 0 {
		return nil
	}
	out := make([]any, 0, len(ms))
	for _, m := range ms {
		args := make([]any, len(m.Args))
		for i, a := range m.Args {
			args[i] = a
		}
		out = append(out, util.NewObj("name", m.Name, "command", m.Command, "args", args, "env", []any{}))
	}
	return out
}

// PermissionModeOf：标签此刻的权限模式（没有这个标签时 ""）。
func (o *Orchestrator) PermissionModeOf(id string) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	t := o.tabLocked(id)
	if t == nil {
		return ""
	}
	return str(t, "permissionMode")
}
