package usage

// claudesubscription.go：Claude Code 订阅额度的兜底读取
//
// Claude Code 额度兜底：用户点「刷新」且状态栏快照缺失 / 过期时，运行官方
// `claude -p /usage --output-format json`，由 Claude Code 自己用自己的登录态去取，Nomi 不接触任何凭据。
// 受限子进程：临时目录当 cwd；关遥测 / 错误上报 / 自动更新；超时 15 秒；stdout 上限 256KB；stderr 丢弃；
// Windows .cmd 垫片逐参引号；GUI PATH 补全（DefaultCliEnv = withCliPath）。

import (
	"errors"
	"os"
	"path/filepath"
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodefs"
)

var ClaudeUsageArgs = []string{
	"-p", "/usage", "--output-format", "json", "--tools", "", "--strict-mcp-config",
	"--setting-sources", "", "--no-session-persistence",
}

const ClaudeUsageTimeoutMs = 15_000

// ClaudeUsageParse = ReturnType<typeof parseClaudeUsageResult>。
type ClaudeUsageParse struct {
	Windows     []QuotaWindow
	Denied      bool
	IsError     bool
	Unsupported bool
}

// ParseClaudeUsageResultFn = claudeUsageParser.parseClaudeUsageResult。claudeUsageParser 由 UsageService 侧
// 实现（同包另一文件）并在 init 里接上；未接上时等同解析抛错（= spawn-failed）。
var ParseClaudeUsageResultFn func(stdout string, now float64) ClaudeUsageParse

// DefaultClaudeBin / DefaultCodexBin：由 core/cli 在 init 时接上（= resolveCliBinAsync('claude'/'codex')）。
var (
	DefaultClaudeBin func() (string, bool)
	DefaultCodexBin  func() (string, bool)
)

// ClaudeUsageEnv = claudeUsageEnv(base)：base 为 nil = withCliPath()。
func ClaudeUsageEnv(base *util.Obj) *util.Obj {
	if base == nil {
		if DefaultCliEnv != nil {
			base = DefaultCliEnv()
		} else {
			base = ProcessEnv()
		}
	}
	o := base.Clone()
	o.Set("DISABLE_TELEMETRY", "1")
	o.Set("DISABLE_ERROR_REPORTING", "1")
	o.Set("DISABLE_AUTOUPDATER", "1")
	o.Set("NO_COLOR", "1")
	return o
}

// ClaudeFetcherDeps = ClaudeFetcherDeps（零值字段 = 默认）。
type ClaudeFetcherDeps struct {
	Invocation CliInvocation
	ResolveBin func() (string, bool)
	Run        func(cmd string, args []string, o RunOptions) (RunResult, error)
	Env        func() *util.Obj
	TmpRoot    string
	Now        func() float64
	TimeoutMs  int
	Platform   string
}

// ClaudeUsageFetcher = class ClaudeUsageFetcher。
type ClaudeUsageFetcher struct {
	d           ClaudeFetcherDeps
	mu          sync.Mutex
	unsupported bool
}

func NewClaudeUsageFetcher(d ClaudeFetcherDeps) *ClaudeUsageFetcher { return &ClaudeUsageFetcher{d: d} }

func (f *ClaudeUsageFetcher) IsUnsupported() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.unsupported
}

// resolveBinSafe = (resolveBin ?? default)().catch(() => null)。
func resolveBinSafe(fn, def func() (string, bool)) string {
	if fn == nil {
		fn = def
	}
	if fn == nil {
		return ""
	}
	bin, ok := "", false
	func() { defer func() { _ = recover() }(); bin, ok = fn() }()
	if !ok {
		return ""
	}
	return bin
}

// Fetch = fetch(plan?)（plan "" = undefined）。
func (f *ClaudeUsageFetcher) Fetch(plan string) (FetchOutcome, error) {
	return f.fetch(plan)
}

func (f *ClaudeUsageFetcher) fetch(plan string) (out FetchOutcome, retErr error) {
	if f.IsUnsupported() {
		return FetchOutcome{Kind: "transient", Reason: "unsupported"}, nil
	}
	bin := resolveBinSafe(f.d.ResolveBin, DefaultClaudeBin)
	args := append([]string(nil), ClaudeUsageArgs...)
	if f.d.Invocation != nil {
		var err error
		bin, args, err = f.d.Invocation("claude", bin, args)
		if err != nil {
			return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}, nil
		}
	}
	if bin == "" {
		return FetchOutcome{Kind: "transient", Reason: "not-installed"}, nil
	}
	root := f.d.TmpRoot
	if root == "" {
		root = os.TempDir()
	}
	dir, err := NodeMkdtemp(filepath.Join(root, "nomi-claude-usage-"))
	if err != nil {
		return FetchOutcome{}, util.JSError{Name: "Error", Message: nodefs.Message(err, "mkdtemp", filepath.Join(root, "nomi-claude-usage-XXXXXX"))}
	}
	var now float64
	if f.d.Now != nil {
		now = f.d.Now()
	} else {
		now = nowMs()
	}
	defer func() { _ = nodefs.RmForce(dir) }()
	defer func() {
		if r := recover(); r != nil {
			out = FetchOutcome{Kind: "transient", Reason: "spawn-failed"}
			retErr = nil
		}
	}()
	run := f.d.Run
	if run == nil {
		run = RunLimited
	}
	envFn := f.d.Env
	if envFn == nil {
		envFn = func() *util.Obj { return ClaudeUsageEnv(nil) }
	}
	to := f.d.TimeoutMs
	if to == 0 {
		to = ClaudeUsageTimeoutMs
	}
	r, err := run(bin, args, RunOptions{Cwd: dir, Env: envFn(), TimeoutMs: to, MaxBytes: StdoutLimit, Platform: f.d.Platform})
	if err != nil {
		var pf *ProcessFailure
		if errors.As(err, &pf) {
			switch pf.Kind {
			case "timeout", "output-limit", "not-installed":
				return FetchOutcome{Kind: "transient", Reason: string(pf.Kind)}, nil
			}
		}
		return FetchOutcome{Kind: "transient", Reason: "spawn-failed"}, nil
	}
	if ParseClaudeUsageResultFn == nil {
		panic(util.JSError{Name: "TypeError", Message: "parseClaudeUsageResult is not wired"})
	}
	p := ParseClaudeUsageResultFn(r.Stdout, now)
	if p.Unsupported {
		f.mu.Lock()
		f.unsupported = true
		f.mu.Unlock()
		return FetchOutcome{Kind: "transient", Reason: "unsupported"}, nil
	}
	if p.Denied {
		return FetchOutcome{Kind: "auth", Reason: "denied"}, nil
	}
	if r.Code == nil || *r.Code != 0 || p.IsError {
		return FetchOutcome{Kind: "transient", Reason: "bad-output"}, nil
	}
	if len(p.Windows) == 0 {
		return FetchOutcome{Kind: "transient", Reason: "no-limits"}, nil
	}
	return FetchOutcome{Kind: "ok", Reading: &QuotaReading{Windows: p.Windows, UpdatedAt: now, Origin: "usage-cmd", Plan: plan}}, nil
}
