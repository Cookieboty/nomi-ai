package mcpserve

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/tools"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type labelKey struct{}

func testServer(t *testing.T) (*Server, *[]string) {
	t.Helper()
	var seen []string
	defs := []tools.Definition{
		{Name: "computer_snapshot", Description: "read", Input: u.NewObj("type", "object"),
			Execute: func(ctx context.Context, in any, _ tools.ExecContext) (any, error) {
				l, _ := ctx.Value(labelKey{}).(string)
				seen = append(seen, l+"|"+tools.ConversationFrom(ctx)+"|"+u.Stringify(in))
				return u.NewObj("ok", true, "data", u.NewObj("tree", "x")), nil
			}},
		{Name: "computer_click", Description: "click", Input: u.NewObj("type", "object"),
			Execute: func(context.Context, any, tools.ExecContext) (any, error) {
				return u.NewObj("ok", false, "error", u.NewObj("code", "user_denied")), nil
			}},
	}
	s := New(Options{Dir: t.TempDir() + "/mcp", Tools: defs,
		Wrap: func(ctx context.Context, l, _ string) context.Context { return context.WithValue(ctx, labelKey{}, l) }})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s, &seen
}

func readCfg(t *testing.T, file string) (url, token string) {
	t.Helper()
	b, err := os.ReadFile(file)
	if err != nil {
		t.Fatal(err)
	}
	var c struct{ URL, Token string }
	_ = json.Unmarshal(b, &c)
	return c.URL, c.Token
}

func post(t *testing.T, url, token, body string, hdr map[string]string) (int, map[string]any) {
	t.Helper()
	req, _ := http.NewRequest(http.MethodPost, url, strings.NewReader(body))
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	for k, v := range hdr {
		req.Header.Set(k, v)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	return resp.StatusCode, m
}

func TestTokenFileAndAuth(t *testing.T) {
	s, _ := testServer(t)
	file, err := s.Launch("tab1", "Claude Code", false)
	if err != nil {
		t.Fatal(err)
	}
	// Windows 没有 POSIX 权限位（os.Stat 总是 0666），只在其他系统上查
	if fi, _ := os.Stat(file); runtime.GOOS != "windows" && fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode %v", fi.Mode().Perm())
	}
	again, _ := s.Launch("tab1", "Claude Code", false)
	if again != file {
		t.Fatal("same tab should reuse its token file")
	}
	url, tok := readCfg(t, file)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	if c, _ := post(t, url, "", ping, nil); c != http.StatusUnauthorized {
		t.Fatalf("no token: %d", c)
	}
	if c, _ := post(t, url, "nope", ping, nil); c != http.StatusUnauthorized {
		t.Fatalf("bad token: %d", c)
	}
	if c, _ := post(t, url, tok, ping, map[string]string{"Origin": "https://evil.example"}); c != http.StatusForbidden {
		t.Fatalf("browser origin: %d", c)
	}
	if c, m := post(t, url, tok, ping, nil); c != 200 || m["result"] == nil {
		t.Fatalf("ping: %d %v", c, m)
	}
	if c, _ := post(t, url, tok, `{"jsonrpc":"2.0","method":"notifications/initialized"}`, nil); c != http.StatusAccepted {
		t.Fatalf("notification: %d", c)
	}
	s.Revoke("tab1")
	if c, _ := post(t, url, tok, ping, nil); c != http.StatusUnauthorized {
		t.Fatalf("revoked token: %d", c)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("revoked token file should be removed")
	}
}

func TestToolsListAndCall(t *testing.T) {
	s, seen := testServer(t)
	file, _ := s.Launch("tab1", "Codex", false)
	url, tok := readCfg(t, file)
	_, m := post(t, url, tok, `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-03-26"}}`, nil)
	if r := m["result"].(map[string]any); r["protocolVersion"] != "2025-03-26" {
		t.Fatalf("initialize: %v", m)
	}
	_, m = post(t, url, tok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil)
	if n := len(m["result"].(map[string]any)["tools"].([]any)); n != 2 {
		t.Fatalf("tools/list: %v", m)
	}
	_, m = post(t, url, tok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"computer_snapshot","arguments":{"app":"Notes"}}}`, nil)
	r := m["result"].(map[string]any)
	if r["isError"] != false || !strings.Contains(r["content"].([]any)[0].(map[string]any)["text"].(string), `"tree"`) {
		t.Fatalf("call: %v", m)
	}
	if got := (*seen)[0]; got != `Codex|cli-tab:tab1|{"app":"Notes"}` {
		t.Fatalf("ctx/args: %s", got)
	}
	_, m = post(t, url, tok, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"computer_click","arguments":{"ref":"@s:e1"}}}`, nil)
	if m["result"].(map[string]any)["isError"] != true {
		t.Fatalf("denied call should be isError: %v", m)
	}
	_, m = post(t, url, tok, `{"jsonrpc":"2.0","id":5,"method":"nope"}`, nil)
	if m["error"] == nil {
		t.Fatalf("unknown method: %v", m)
	}
}

func TestReadOnlyHidesActions(t *testing.T) {
	s, _ := testServer(t)
	file, _ := s.Launch("tab1", "Claude Code", true)
	url, tok := readCfg(t, file)
	_, m := post(t, url, tok, `{"jsonrpc":"2.0","id":1,"method":"tools/list"}`, nil)
	list := m["result"].(map[string]any)["tools"].([]any)
	if len(list) != 1 || list[0].(map[string]any)["name"] != "computer_snapshot" {
		t.Fatalf("plan mode should only list read tools: %v", list)
	}
	_, m = post(t, url, tok, `{"jsonrpc":"2.0","id":2,"method":"tools/call","params":{"name":"computer_click","arguments":{}}}`, nil)
	if m["error"] == nil {
		t.Fatalf("plan mode click should be rejected: %v", m)
	}
}

func TestBridge(t *testing.T) {
	s, _ := testServer(t)
	file, _ := s.Launch("tab1", "Gemini CLI", false)
	in := strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"ping"}` + "\n" +
		`{"jsonrpc":"2.0","method":"notifications/initialized"}` + "\n" +
		`{"jsonrpc":"2.0","id":2,"method":"tools/list"}` + "\n")
	var out, errOut bytes.Buffer
	if code := Bridge(file, in, &out, &errOut); code != 0 {
		t.Fatalf("exit %d: %s", code, errOut.String())
	}
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	if len(lines) != 2 {
		t.Fatalf("want 2 responses (notification has none), got %q", out.String())
	}
	for _, l := range lines {
		var m map[string]any
		if json.Unmarshal([]byte(l), &m) != nil || m["result"] == nil {
			t.Fatalf("bad line %q", l)
		}
	}
}

func TestBridgeServerGone(t *testing.T) {
	s, _ := testServer(t)
	file, _ := s.Launch("tab1", "Codex", false)
	s.Close()
	// Close 删掉了 token 文件：桥接直接报错退出
	if code := Bridge(file, strings.NewReader(""), io.Discard, io.Discard); code != 1 {
		t.Fatalf("missing token file should exit 1, got %d", code)
	}
}

func TestStopAllBlocksUntilResume(t *testing.T) {
	s, _ := testServer(t)
	file, _ := s.Launch("tab1", "Codex", false)
	_, _ = s.Launch("idle", "Codex", false)
	url, tok := readCfg(t, file)
	call := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"computer_snapshot","arguments":{}}}`
	post(t, url, tok, call, nil) // 最近在操作
	s.mu.Lock()
	old := s.tabs["tab1"].ctx
	s.mu.Unlock()
	if got := s.StopAll(); len(got) != 1 || got[0] != "tab1" {
		t.Fatalf("only the recently active tab is stopped: %v", got)
	}
	if old.Err() == nil || !s.Stopped("tab1") || s.Stopped("idle") {
		t.Fatal("stopped state")
	}
	_, m := post(t, url, tok, call, nil)
	if r := m["result"].(map[string]any); r["isError"] != true || !strings.Contains(u.Stringify(r), "stopped") {
		t.Fatalf("calls after stop must be refused: %v", m)
	}
	s.Resume("tab1")
	_, m = post(t, url, tok, call, nil)
	if r := m["result"].(map[string]any); r["isError"] != false {
		t.Fatalf("resumed: %v", m)
	}
	s.mu.Lock()
	cur := s.tabs["tab1"].ctx
	s.mu.Unlock()
	if cur.Err() != nil || tools.ConversationFrom(cur) != "cli-tab:tab1" {
		t.Fatal("resume gives a fresh context with the same conversation")
	}
}

func TestRevokeExcept(t *testing.T) {
	s, _ := testServer(t)
	f1, _ := s.Launch("a", "Codex", false)
	f2, _ := s.Launch("b", "Codex", false)
	s.RevokeExcept(map[string]bool{"a": true})
	if _, err := os.Stat(f1); err != nil {
		t.Fatal("alive tab keeps its token")
	}
	if _, err := os.Stat(f2); !os.IsNotExist(err) {
		t.Fatal("closed tab's token file is removed")
	}
	url, tok := readCfg(t, f1)
	if c, _ := post(t, url, tok, `{"jsonrpc":"2.0","id":1,"method":"ping"}`, nil); c != 200 {
		t.Fatal(c)
	}
}

// 只读按标签此刻的权限模式实时判断：切到计划模式后写操作立刻不可用，token 不换
func TestReadOnlyFollowsMode(t *testing.T) {
	mode := "default"
	s := New(Options{Dir: t.TempDir() + "/mcp", Tools: []tools.Definition{
		{Name: "computer_snapshot", Execute: func(context.Context, any, tools.ExecContext) (any, error) { return u.NewObj("ok", true), nil }},
		{Name: "computer_click", Execute: func(context.Context, any, tools.ExecContext) (any, error) { return u.NewObj("ok", true), nil }},
	}, ReadOnly: func(string) bool { return mode == "plan" }})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	file, _ := s.Launch("tab1", "Codex", false)
	url, tok := readCfg(t, file)
	click := `{"jsonrpc":"2.0","id":1,"method":"tools/call","params":{"name":"computer_click","arguments":{}}}`
	if _, m := post(t, url, tok, click, nil); m["error"] != nil {
		t.Fatalf("default mode can click: %v", m)
	}
	mode = "plan"
	if _, m := post(t, url, tok, click, nil); m["error"] == nil {
		t.Fatalf("plan mode must refuse writes right away: %v", m)
	}
	// 重新 Launch（换模式后进程没重启也可能再次注入）：token 不变
	if again, _ := s.Launch("tab1", "Codex", true); again != file {
		t.Fatal("token file must not rotate on a mode change")
	}
}

func TestCustomContextServerOptions(t *testing.T) {
	avail := false
	s := New(Options{
		Dir:                t.TempDir() + "/ctx-mcp",
		ServerName:         ContextServerName,
		Instructions:       "context instructions",
		UnavailableMessage: "context bridge off",
		IsReadTool:         func(name string) bool { return name == "memory_search" || name == "kb_search" },
		Tools: []tools.Definition{
			{
				Name:      "memory_search",
				Available: func() bool { return avail },
				Execute:   func(context.Context, any, tools.ExecContext) (any, error) { return u.NewObj("ok", true), nil },
			},
			{
				Name:      "memory_remember",
				Available: func() bool { return avail },
				Execute:   func(context.Context, any, tools.ExecContext) (any, error) { return u.NewObj("ok", true), nil },
			},
		},
	})
	if err := s.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)

	roFile, err := s.Launch("mainchat:c1", "Claude Code", true)
	if err != nil {
		t.Fatal(err)
	}
	url, tok := readCfg(t, roFile)

	_, initResp := post(t, url, tok, `{"jsonrpc":"2.0","id":1,"method":"initialize"}`, nil)
	res := initResp["result"].(map[string]any)
	info := res["serverInfo"].(map[string]any)
	if info["name"] != ContextServerName || res["instructions"] != "context instructions" {
		t.Fatalf("unexpected initialize: %v", res)
	}

	_, listResp := post(t, url, tok, `{"jsonrpc":"2.0","id":2,"method":"tools/list"}`, nil)
	toolList := listResp["result"].(map[string]any)["tools"].([]any)
	if len(toolList) != 1 || toolList[0].(map[string]any)["name"] != "memory_search" {
		t.Fatalf("readOnly mode must keep only read tools, got %v", toolList)
	}

	// Custom UnavailableMessage when tool Available() returns false.
	_, callResp := post(t, url, tok, `{"jsonrpc":"2.0","id":3,"method":"tools/call","params":{"name":"memory_search","arguments":{}}}`, nil)
	callResult := callResp["result"].(map[string]any)
	if callResult["isError"] != true {
		t.Fatalf("expected error result when unavailable: %v", callResult)
	}
	text := callResult["content"].([]any)[0].(map[string]any)["text"].(string)
	if !strings.Contains(text, "context bridge off") {
		t.Fatalf("expected custom UnavailableMessage, got %s", text)
	}

	avail = true
	_, okResp := post(t, url, tok, `{"jsonrpc":"2.0","id":4,"method":"tools/call","params":{"name":"memory_search","arguments":{}}}`, nil)
	if okResp["result"].(map[string]any)["isError"] == true {
		t.Fatalf("expected memory_search to succeed when available: %v", okResp)
	}
}
