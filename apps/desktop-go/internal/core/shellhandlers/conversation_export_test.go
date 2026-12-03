package shellhandlers_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/shellhandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/procs"
)

func TestConversationExportFile(t *testing.T) {
	dir := t.TempDir()
	var gotDefaultName, gotFilter string
	var gotExts []string
	cancel := false

	r := contract.NewRouter()
	shellhandlers.Install(shellhandlers.Deps{
		UserData: dir, Router: r, SystemLangs: []string{"zh-CN"},
		ThemeDialogs: shellhandlers.ThemeDialogs{
			SaveFile: func(_, defaultName, filterName string, exts []string) (string, error) {
				gotDefaultName = defaultName
				gotFilter = filterName
				gotExts = append([]string(nil), exts...)
				if cancel {
					return "", nil
				}
				return filepath.Join(dir, defaultName), nil
			},
		},
	})
	procs.Install(r)

	ch := make(chan contract.ServerFrame, 8)
	s := r.NewSession(context.Background(), contract.Caller{Surface: "chat"}, func(f contract.ServerFrame) { ch <- f })
	defer s.Close()

	// Markdown 导出与默认文件名清洗（含路径穿越、非法字符、控制字符）
	in := `{"defaultName":"../../bad:name*?\u0001","format":"md","content":"# Hello\n\nWorld\n"}`
	f := call(t, s, ch, "conversations.exportFile", in)
	if string(f["t"]) != `"res"` {
		t.Fatalf("export md failed: %s %s", f["t"], f["error"])
	}
	var out struct {
		Ok   bool    `json:"ok"`
		Path *string `json:"path"`
	}
	if err := json.Unmarshal(f["output"], &out); err != nil {
		t.Fatalf("unmarshal md output: %v", err)
	}
	if !out.Ok || out.Path == nil {
		t.Fatalf("unexpected md output: %+v", out)
	}
	if gotFilter != "Markdown" || len(gotExts) != 1 || gotExts[0] != "md" {
		t.Fatalf("unexpected md filter: %q %v", gotFilter, gotExts)
	}
	if gotDefaultName != "bad-name---.md" {
		t.Fatalf("unexpected sanitized default name: %q", gotDefaultName)
	}
	raw, err := os.ReadFile(*out.Path)
	if err != nil || string(raw) != "# Hello\n\nWorld\n" {
		t.Fatalf("exported md content mismatch: %q %v", string(raw), err)
	}

	// JSON 导出
	inJSON := `{"defaultName":"...","format":"json","content":"{\"version\":1}"}`
	f = call(t, s, ch, "conversations.exportFile", inJSON)
	if string(f["t"]) != `"res"` {
		t.Fatalf("export json failed: %s %s", f["t"], f["error"])
	}
	out = struct {
		Ok   bool    `json:"ok"`
		Path *string `json:"path"`
	}{}
	if err := json.Unmarshal(f["output"], &out); err != nil {
		t.Fatalf("unmarshal json output: %v", err)
	}
	if !out.Ok || out.Path == nil || gotDefaultName != "conversation.json" {
		t.Fatalf("unexpected json output: %+v default=%q", out, gotDefaultName)
	}
	if gotFilter != "JSON" || len(gotExts) != 1 || gotExts[0] != "json" {
		t.Fatalf("unexpected json filter: %q %v", gotFilter, gotExts)
	}

	// 用户取消保存返回 ok: false
	cancel = true
	f = call(t, s, ch, "conversations.exportFile", `{"defaultName":"chat.md","format":"md","content":"x"}`)
	if string(f["t"]) != `"res"` {
		t.Fatalf("cancel failed: %s %s", f["t"], f["error"])
	}
	out = struct {
		Ok   bool    `json:"ok"`
		Path *string `json:"path"`
	}{}
	if err := json.Unmarshal(f["output"], &out); err != nil {
		t.Fatalf("unmarshal cancel output: %v", err)
	}
	if out.Ok || out.Path != nil {
		t.Fatalf("expected cancel ok=false, got: %+v", out)
	}

	// 未提供 SaveFile 时返回 UNAVAILABLE
	r2 := contract.NewRouter()
	shellhandlers.Install(shellhandlers.Deps{
		UserData: t.TempDir(), Router: r2, SystemLangs: []string{"zh-CN"},
	})
	procs.Install(r2)
	ch2 := make(chan contract.ServerFrame, 8)
	s2 := r2.NewSession(context.Background(), contract.Caller{Surface: "chat"}, func(f contract.ServerFrame) { ch2 <- f })
	defer s2.Close()
	f = call(t, s2, ch2, "conversations.exportFile", `{"defaultName":"chat.md","format":"md","content":"x"}`)
	if string(f["t"]) != `"err"` || !strings.Contains(string(f["error"]), "UNAVAILABLE") {
		t.Fatalf("expected UNAVAILABLE, got: %s %s", f["t"], f["error"])
	}
}
