package gwstore

import (
	"testing"

	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 各模型窗口下的预算数值
func TestNomiContextBudget(t *testing.T) {
	for _, c := range [][5]float64{
		{200_000, 64_000, 32_000, 168_000, 159_600},
		{8_192, 32_000, 2_048, 6_144, 5_836},
		{1_000_000, 0, 32_000, 968_000, 919_600},
		{128_000, 8_192, 8_192, 119_808, 113_817},
	} {
		w, r, b, ca := NomiContextBudget(c[0], c[1])
		if w != c[0] || r != c[2] || b != c[3] || ca != c[4] {
			t.Errorf("ctx %v maxOutput %v: got %v %v %v %v", c[0], c[1], w, r, b, ca)
		}
	}
}

func TestApplyNomiContext(t *testing.T) {
	info := u.NewObj("budget", float64(168_000))
	var roles []string
	o := map[string]any{"messages": []any{}}
	ApplyNomiContext(o, "agentStream", func(r string) *u.Obj { roles = append(roles, r); return info })
	ctx, _ := o["context"].(map[string]any)
	if ctx["maxTokens"] != float64(168_000) || ctx["maxMessages"] != float64(NomiMaxMessages) || len(roles) != 1 || roles[0] != "agent-tools" {
		t.Fatalf("got %v roles %v", o["context"], roles)
	}
	explicit := map[string]any{"context": false}
	ApplyNomiContext(explicit, "stream", func(string) *u.Obj { return info })
	if explicit["context"] != false {
		t.Fatal("explicit context overwritten")
	}
	pinned := map[string]any{"provider": "x"}
	ApplyNomiContext(pinned, "stream", func(string) *u.Obj { return info })
	if _, ok := pinned["context"]; ok {
		t.Fatal("pinned provider got a budget")
	}
	none := map[string]any{}
	ApplyNomiContext(none, "stream", func(string) *u.Obj { return nil })
	if _, ok := none["context"]; ok {
		t.Fatal("no model but got a budget")
	}
	if ChatRoleOf("summary", "agentStream") != "summary" || ChatRoleOf(nil, "agent") != "agent-tools" || ChatRoleOf("bogus", "stream") != "chat" {
		t.Fatal("ChatRoleOf")
	}
}

func TestExtraLongContextAndApplyWith(t *testing.T) {
	if got := ExtraLongContext(map[string]any{}); got != nil {
		t.Fatalf("missing extra: %v", *got)
	}
	if got := ExtraLongContext(map[string]any{"extra": map[string]any{"longContext": "yes"}}); got != nil {
		t.Fatalf("non-bool longContext: %v", *got)
	}
	if got := ExtraLongContext(map[string]any{"extra": map[string]any{"longContext": true}}); got == nil || !*got {
		t.Fatalf("expected true, got %v", got)
	}
	if got := ExtraLongContext(map[string]any{"extra": map[string]any{"longContext": false}}); got == nil || *got {
		t.Fatalf("expected false, got %v", got)
	}

	var gotRole string
	var gotLong *bool
	o := map[string]any{
		"messages": []any{},
		"extra":    map[string]any{"longContext": true},
	}
	ApplyNomiContextWith(o, "agentStream", func(r string, lc *bool) *u.Obj {
		gotRole = r
		gotLong = lc
		return u.NewObj("budget", float64(900_000))
	})
	if gotRole != "agent-tools" || gotLong == nil || !*gotLong {
		t.Fatalf("forwarded role=%q long=%v", gotRole, gotLong)
	}
	ctx, _ := o["context"].(map[string]any)
	if ctx["maxTokens"] != float64(900_000) {
		t.Fatalf("context budget = %v", ctx["maxTokens"])
	}
}

func TestServiceNomiContextWithLongContext(t *testing.T) {
	dir := t.TempDir()
	s := NewServiceForUserData(dir, nil, nil)
	s.AttachRuntime(RuntimeDeps{Root: dir, Lazy: true, Env: map[string]string{},
		Fork: func() GatewayChild { return &syncChild{} }})
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	s.Start()
	defer s.Dispose()

	// deepseek-v4.1-flash 在目录里分档：standard=262144, context=1048576
	saved, err := s.UpsertProvider(mustObj(t, `{
		"name":"MAAS","urls":{"chat":"https://maas.example.com/v1"},
		"newKeys":[{"value":"sk-test-1234567890"}],
		"models":[{"id":"deepseek-v4.1-flash","enabled":true}]
	}`))
	if err != nil {
		t.Fatal(err)
	}
	pid, _ := saved.Get("id").(string)
	if err := s.SetAssignment("nomi", mustObj(t, `{"models":{"main":"`+pid+`/deepseek-v4.1-flash"}}`)); err != nil {
		t.Fatal(err)
	}

	if got := s.NomiContextWith("chat", nil); got == nil || got.Get("window") != float64(262_144) {
		t.Fatalf("default window = %v", got)
	}
	tr, fl := true, false
	if got := s.NomiContextWith("chat", &tr); got == nil || got.Get("window") != float64(1_048_576) {
		t.Fatalf("longContext=true window = %v", got)
	}
	if got := s.NomiContextWith("chat", &fl); got == nil || got.Get("window") != float64(262_144) {
		t.Fatalf("longContext=false window = %v", got)
	}

	// 旧数据里模型级 longContext: true 会被忽略：nil 仍按标准窗口(262144)，只有会话级 &tr 才切到 1M
	if _, err := s.UpsertProvider(mustObj(t, `{
		"id":"`+pid+`","name":"MAAS","urls":{"chat":"https://maas.example.com/v1"},
		"models":[{"id":"deepseek-v4.1-flash","enabled":true,"longContext":true}]
	}`)); err != nil {
		t.Fatal(err)
	}
	if got := s.NomiContextWith("chat", nil); got == nil || got.Get("window") != float64(262_144) {
		t.Fatalf("legacy model longContext should be ignored, got = %v", got)
	}
	if got := s.NomiContextWith("chat", &tr); got == nil || got.Get("window") != float64(1_048_576) {
		t.Fatalf("session longContext=true window = %v", got)
	}

	// 旧 store.json 里即使残留 contextTier，也不再封顶模型/会话窗口
	s.lock()
	s.Store.Snapshot().Set("contextTier", float64(128_000))
	s.Store.Publish()
	s.unlock()
	if got := s.NomiContextWith("chat", &tr); got == nil || got.Get("window") != float64(1_048_576) {
		t.Fatalf("legacy contextTier should be ignored, got window = %v", got)
	}
	tok1M := float64(1_048_576)
	if got := s.NomiContextWithTokens("chat", nil, &tok1M); got == nil || got.Get("window") != float64(1_048_576) {
		t.Fatalf("legacy contextTier should be ignored in NomiContextWithTokens, got = %v", got)
	}
	if am := s.AgentMetaWithTokens(pid+"/deepseek-v4.1-flash", nil, &tok1M); am == nil || am.Ctx == nil || *am.Ctx != float64(1_048_576) {
		t.Fatalf("legacy contextTier should be ignored in AgentMetaWithTokens, got = %v", am)
	}

	// 验证精确上下文窗口 tokens 覆盖与物理上限钳位
	tok512k := float64(524_288)
	if got := s.NomiContextWithTokens("chat", nil, &tok512k); got == nil || got.Get("window") != float64(524_288) {
		t.Fatalf("exact 512k window = %v", got)
	}
	tok4M := float64(4_000_000)
	if got := s.NomiContextWithTokens("chat", nil, &tok4M); got == nil || got.Get("window") != float64(1_048_576) {
		t.Fatalf("clamped max window = %v", got)
	}
	tok8k := float64(8_000)
	if got := s.NomiContextWithTokens("chat", nil, &tok8k); got == nil || got.Get("window") != float64(16_384) {
		t.Fatalf("clamped min window = %v", got)
	}
}
