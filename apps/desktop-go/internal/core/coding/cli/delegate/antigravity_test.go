package delegate

import (
	"context"
	"slices"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestAntigravityEnabledForDelegationAndRouting(t *testing.T) {
	if !slices.Contains(DelegateClis, "antigravity") {
		t.Fatalf("DelegateClis must include antigravity: %v", DelegateClis)
	}

	_, presets, _ := DeriveEffectiveRoutingWithEnv(util.NewObj(), RoutingEnv{
		Installed: []string{"antigravity"},
		HasLocal:  func(c string) bool { return c == "antigravity" },
		OfficialModels: func(c, src string) []string {
			if c == "antigravity" && src == "local" {
				return []string{"auto", "gemini-4-neon", "gemini-4-carbon"}
			}
			return nil
		},
	})

	for _, id := range []string{"high", "balanced", "low"} {
		if p := FindPreset(presets, id); p == nil || util.Str(p.Get("cli")) != "antigravity" {
			t.Fatalf("preset %q should resolve to antigravity when it is the only installed cli: %s", id, util.Stringify(p))
		}
	}

	dir := t.TempDir()
	sc := util.NewObj(
		"installed", []any{"antigravity"},
		"granted", []any{dir},
		"recent", []any{dir},
	)
	log := &envLog{}
	svc := New(Deps{
		Root:          t.TempDir(),
		Harness:       &fakeHarness{sc: sc, base: dir, log: log, cancelCh: make(chan struct{}, 2)},
		Desktop:       &fakeDesktop{sc: sc, base: dir, log: log},
		Events:        fakeEvents{log},
		Edits:         NewEditLog(),
		Tasks:         newFakeTasks(),
		RetryBackoff:  func(int) time.Duration { return 0 },
		HasLocalLogin: func(k string) bool { return k == "antigravity" },
	})
	st := svc.Settings()
	localAvail := util.AsObj(st.Get("localAvailable"))
	if localAvail == nil || localAvail.Get("antigravity") != true {
		t.Fatalf("Settings().localAvailable must mark antigravity=true, got %s", util.Stringify(localAvail))
	}
	pinned, err := svc.Pin("antigravity", "turn-1")
	if err != nil || pinned != "antigravity" {
		t.Fatalf("Pin(\"antigravity\") = (%q, %v), want (\"antigravity\", nil)", pinned, err)
	}
	disp, err := svc.Dispatch(context.Background(), DispatchInput{Cli: "antigravity", Goal: "fix tests", ConversationID: "conv-1"})
	if err != nil || util.Str(disp.Get("cli")) != "antigravity" {
		t.Fatalf("Dispatch(Cli: \"antigravity\") failed: disp=%s err=%v", util.Stringify(disp), err)
	}
}
