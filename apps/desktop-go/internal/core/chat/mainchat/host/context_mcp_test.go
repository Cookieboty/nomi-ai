package host

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat/acprt"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat/claudert"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/mainchat/codexrt"
)

func TestContextMcpHostInjectionAndBridges(t *testing.T) {
	ud := t.TempDir()
	projDir := filepath.Join(ud, "repo")
	if err := os.MkdirAll(projDir, 0o755); err != nil {
		t.Fatal(err)
	}
	projs := migrationStore(ud)
	p, err := projs.Create("test", projDir, nil)
	if err != nil {
		t.Fatal(err)
	}
	conv := convstore.New(filepath.Join(ud, "conversations"))
	putConv(t, conv, map[string]any{"id": "c1", "projectId": p.ID})

	cache := newManagedLaunchCache(nil)
	memOn, kbOn := true, false
	var gotCalls []string
	deps := Deps{
		ContextMcp: func(convID, label string, readOnly bool) *McpServerSpec {
			gotCalls = append(gotCalls, convID+"|"+label+"|"+map[bool]string{true: "ro", false: "rw"}[readOnly])
			return &McpServerSpec{
				Name:    "nomi-context",
				Command: "/Applications/Nomi.app/Contents/MacOS/Nomi",
				Args:    []string{"--context-mcp", filepath.Join(ud, "tok.json")},
			}
		},
		ContextBridgeStatus: func() (bool, bool) {
			return memOn, kbOn
		},
	}

	cc, err := claudeConfigFor(conv, projs, claudert.Config{Executable: "/usr/bin/claude", ConfigDir: ud}, mainchat.RuntimeConfig{PermissionMode: "deny"}, "c1", deps, cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(cc.ExtraMcp) != 1 || cc.ExtraMcp[0].Name != "nomi-context" {
		t.Fatalf("claude ExtraMcp = %+v", cc.ExtraMcp)
	}
	cx, err := codexConfigFor(conv, projs, codexrt.Config{Executable: "/usr/bin/codex", ConfigDir: ud}, mainchat.RuntimeConfig{PermissionMode: "ask"}, "c1", deps, cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(cx.McpServers) != 1 || cx.McpServers[0].Name != "nomi-context" {
		t.Fatalf("codex McpServers = %+v", cx.McpServers)
	}
	ac, err := acpConfigFor(conv, projs, acprt.Config{BackendID: "gemini", Executable: "/usr/bin/gemini", ConfigDir: ud}, mainchat.RuntimeConfig{}, "c1", deps, cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(ac.McpServers) != 1 || ac.McpServers[0].Name != "nomi-context" {
		t.Fatalf("gemini acp McpServers = %+v", ac.McpServers)
	}
	ag, err := acpConfigFor(conv, projs, acprt.Config{BackendID: "antigravity", Executable: "/usr/bin/agy", ConfigDir: ud}, mainchat.RuntimeConfig{}, "c1", deps, cache)
	if err != nil {
		t.Fatal(err)
	}
	if len(ag.McpServers) != 1 || ag.McpServers[0].Name != "nomi-context" {
		t.Fatalf("antigravity acp McpServers = %+v", ag.McpServers)
	}

	if gotCalls[0] != "c1|Claude Code|ro" || gotCalls[1] != "c1|Codex|rw" || len(gotCalls) != 4 {
		t.Fatalf("unexpected contextMcp calls = %v", gotCalls)
	}

	// Default Deps{} preserves legacy Bridges copy.
	r := mainchat.New(conv, func(string) {})
	defChoices := managedChoices(conv, projs, r, "c1")
	for _, ch := range defChoices {
		if ch.ID == "claude" && ch.Bridges.MCP.Status != "unsupported" {
			t.Fatalf("default Deps{} must keep claude MCP unsupported, got %+v", ch.Bridges.MCP)
		}
	}

	// Non-nil ContextMcp dynamically updates Bridges according to ContextBridgeStatus.
	choices := managedChoicesWith(conv, projs, r, "c1", deps)
	for _, ch := range choices {
		if ch.ID == "claude" {
			if ch.Bridges.MCP.Status != "bridged" || ch.Bridges.Memory.Status != "bridged" || ch.Bridges.Knowledge.Status != "unsupported" {
				t.Fatalf("unexpected live bridges (memOn=true, kbOn=false): %+v", ch.Bridges)
			}
		}
	}
	kbOn = true
	b := liveBridgesFor("claude", deps)
	if b.Knowledge.Status != "bridged" {
		t.Fatalf("expected Knowledge bridged after toggle, got %+v", b.Knowledge)
	}
}
