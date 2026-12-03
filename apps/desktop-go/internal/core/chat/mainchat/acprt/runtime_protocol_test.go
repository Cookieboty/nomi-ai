package acprt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/drivers"
	cr "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/conversationruntime"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/cli"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestIdentityIncludesSortedExtraDirsAndAntigravityKeepsElicitationDisabled(t *testing.T) {
	tmp := t.TempDir()
	fakeBin := filepath.Join(tmp, "gemini")
	fakeRepo := filepath.Join(tmp, "repo")
	if err := os.WriteFile(fakeBin, []byte("#!/bin/sh\n"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fakeRepo, 0o700); err != nil {
		t.Fatal(err)
	}
	binInfo, err := os.Stat(fakeBin)
	if err != nil {
		t.Fatal(err)
	}
	repoInfo, err := os.Stat(fakeRepo)
	if err != nil {
		t.Fatal(err)
	}

	id1 := identityFor(Config{
		BackendID:  "gemini",
		Executable: fakeBin,
		Cwd:        fakeRepo,
		ExtraDirs:  []string{"/b", "/a"},
	}, binInfo, repoInfo)
	id2 := identityFor(Config{
		BackendID:  "gemini",
		Executable: fakeBin,
		Cwd:        fakeRepo,
		ExtraDirs:  []string{"/a", "/b"},
	}, binInfo, repoInfo)
	id3 := identityFor(Config{
		BackendID:  "gemini",
		Executable: fakeBin,
		Cwd:        fakeRepo,
		ExtraDirs:  []string{"/a"},
	}, binInfo, repoInfo)
	if id1.LaunchFingerprint != id2.LaunchFingerprint {
		t.Fatalf("expected canonical sorted ExtraDirs fingerprint match: %q vs %q", id1.LaunchFingerprint, id2.LaunchFingerprint)
	}
	if id1.LaunchFingerprint == id3.LaunchFingerprint {
		t.Fatalf("expected different ExtraDirs to yield distinct fingerprints")
	}

	if runtime.GOOS == "windows" {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	rpcLog := filepath.Join(dir, "rpc.log")
	t.Setenv("GO_ACP_HELPER_MODE", "agy_compliance")
	t.Setenv("GO_ACP_RPC_LOG", rpcLog)
	wrapper := filepath.Join(dir, "acp-cli")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestHelperAcpProcess$\n", exe)
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	// Verify via Factory with OnQuestion configured that antigravity still omits elicitation.
	proj := filepath.Join(dir, "proj")
	cfgDir := filepath.Join(dir, "cfg")
	_ = os.MkdirAll(proj, 0o700)
	_ = os.MkdirAll(cfgDir, 0o700)
	f2 := New("antigravity", func(string) (Config, error) {
		return Config{
			BackendID:  "antigravity",
			Executable: wrapper,
			Cwd:        proj,
			ConfigDir:  cfgDir,
			ExtraDirs:  []string{filepath.Join(dir, "extra")},
			OnQuestion: func(string, *util.Obj, func(*util.Obj, bool)) {},
		}, nil
	})
	defer f2.Release("conv-agy-no-elic")
	target, err := f2.Target("conv-agy-no-elic")
	if err != nil {
		t.Fatal(err)
	}
	r := target.Runtime.(*Runtime)
	rec := r.Recover(context.Background(), cr.RecoveryRequest{
		Token: cr.AttemptToken{ConversationID: "conv-agy-no-elic", AttemptID: "a1", Generation: 1},
	})
	if rec.Kind != cr.RecoveryNew {
		t.Fatalf("recover = %+v", rec)
	}
	raw, err := os.ReadFile(rpcLog)
	if err != nil {
		t.Fatal(err)
	}
	var checkedInit bool
	for _, line := range splitNonEmptyLines(string(raw)) {
		var msg map[string]any
		if json.Unmarshal([]byte(line), &msg) != nil || msg["method"] != "initialize" {
			continue
		}
		checkedInit = true
		params, _ := msg["params"].(map[string]any)
		cc, _ := params["clientCapabilities"].(map[string]any)
		if _, has := cc["elicitation"]; has {
			t.Fatalf("antigravity must not advertise elicitation even when OnQuestion is set: %s", line)
		}
	}
	if !checkedInit {
		t.Fatal("missing initialize RPC log")
	}
}

func TestRuntimeApproveOptionAndRuntimeEvents(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script fixture")
	}
	r, release := newHelperRuntime(t, "gemini", "approval_allow")
	defer release()

	ctx := context.Background()
	tok := cr.AttemptToken{ConversationID: "conv-opt", AttemptID: "a1", Generation: 1}
	rec := r.Recover(ctx, cr.RecoveryRequest{Token: tok})
	if rec.Kind != cr.RecoveryNew {
		t.Fatalf("recover = %+v", rec)
	}

	var mu sync.Mutex
	var approvalEvent cr.Event
	approvalCh := make(chan struct{}, 1)
	done := make(chan cr.Event, 1)
	sub := r.Start(ctx, cr.RuntimeRequest{
		Token:           tok,
		NativeSessionID: rec.NativeSessionID,
		Plan:            cr.Plan{ID: "p-1", RequestBody: "need permission"},
	}, func(e cr.Event) error {
		if e.Kind == cr.EventApproval {
			mu.Lock()
			approvalEvent = e
			mu.Unlock()
			select {
			case approvalCh <- struct{}{}:
			default:
			}
		}
		if e.Kind == cr.EventCompleted || e.Kind == cr.EventFailed {
			done <- e
		}
		return nil
	})
	if sub.Kind != cr.SubmitAccepted {
		t.Fatalf("Start = %+v", sub)
	}

	<-approvalCh
	mu.Lock()
	ev := approvalEvent
	mu.Unlock()
	if ev.ApprovalInfo == nil || len(ev.ApprovalInfo.Options) != 2 || ev.ApprovalInfo.Options[0].ID != "allow-once" {
		t.Fatalf("expected ApprovalInfo.Options populated, got %+v", ev.ApprovalInfo)
	}
	if err := r.Approve(ctx, cr.ApprovalDecision{
		Token:           tok,
		NativeSessionID: rec.NativeSessionID,
		ApprovalID:      ev.ApprovalID,
		Allow:           true,
		OptionID:        "allow-once",
	}); err != nil {
		t.Fatalf("Approve with OptionID: %v", err)
	}
	if last := <-done; last.Kind != cr.EventCompleted {
		t.Fatalf("expected EventCompleted, got %+v", last)
	}
}

func TestRuntimeApproveOptionRejectsUnofferedOrContradictoryOption(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX script fixture")
	}
	r, release := newHelperRuntime(t, "gemini", "approval_deny")
	defer release()

	ctx := context.Background()
	tok := cr.AttemptToken{ConversationID: "conv-opt-deny", AttemptID: "a1", Generation: 1}
	rec := r.Recover(ctx, cr.RecoveryRequest{Token: tok})
	if rec.Kind != cr.RecoveryNew {
		t.Fatalf("recover = %+v", rec)
	}
	approvalCh := make(chan string, 1)
	done := make(chan cr.Event, 1)
	sub := r.Start(ctx, cr.RuntimeRequest{
		Token:           tok,
		NativeSessionID: rec.NativeSessionID,
		Plan:            cr.Plan{ID: "p-1", RequestBody: "need permission"},
	}, func(e cr.Event) error {
		if e.Kind == cr.EventApproval {
			select {
			case approvalCh <- e.ApprovalID:
			default:
			}
		}
		if e.Kind == cr.EventCompleted || e.Kind == cr.EventFailed {
			done <- e
		}
		return nil
	})
	if sub.Kind != cr.SubmitAccepted {
		t.Fatalf("Start = %+v", sub)
	}
	approvalID := <-approvalCh
	decide := func(allow bool, optionID string) error {
		return r.Approve(ctx, cr.ApprovalDecision{Token: tok, NativeSessionID: rec.NativeSessionID, ApprovalID: approvalID, Allow: allow, OptionID: optionID})
	}
	if err := decide(true, "made-up"); !errors.Is(err, drivers.ErrPermissionOption) {
		t.Fatalf("unoffered optionId: err = %v, want ErrPermissionOption", err)
	}
	if err := decide(false, "allow-once"); !errors.Is(err, drivers.ErrPermissionOption) {
		t.Fatalf("allow=false with allow_* option: err = %v, want ErrPermissionOption", err)
	}
	if err := decide(true, "deny-once"); !errors.Is(err, drivers.ErrPermissionOption) {
		t.Fatalf("allow=true with reject_* option: err = %v, want ErrPermissionOption", err)
	}
	if err := decide(false, "deny-once"); err != nil {
		t.Fatalf("matching reject option: %v", err)
	}
	if last := <-done; last.Kind != cr.EventFailed {
		t.Fatalf("rejected approval must fail the turn, got %+v", last)
	}
}

func splitNonEmptyLines(s string) []string {
	var out []string
	start := 0
	for i := 0; i <= len(s); i++ {
		if i == len(s) || s[i] == '\n' {
			line := s[start:i]
			if len(line) > 0 && line[len(line)-1] == '\r' {
				line = line[:len(line)-1]
			}
			if line != "" {
				out = append(out, line)
			}
			start = i + 1
		}
	}
	return out
}

func TestAntigravityDefaultAutoFallsBackToAcceptEditsAndSyncsAvailableModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell wrapper fixture")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cli.ClearLocalAuthCache("")
	t.Cleanup(func() { cli.ClearLocalAuthCache("") })

	dir := t.TempDir()
	proj := filepath.Join(dir, "proj")
	cfg := filepath.Join(dir, "cfg")
	modeLog := filepath.Join(dir, "set_mode.txt")
	for _, d := range []string{proj, cfg} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GO_ACP_HELPER_MODE", "agy_auto_fallback")
	t.Setenv("GO_ACP_SET_MODE_LOG", modeLog)
	t.Setenv("GO_ACP_SET_MODE_APPEND", "1")
	wrapper := filepath.Join(dir, "acp-cli")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestHelperAcpProcess$\n", exe)
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	f := New("antigravity", func(string) (Config, error) {
		return Config{BackendID: "antigravity", Executable: wrapper, Cwd: proj, ConfigDir: cfg}, nil
	})
	defer f.Release("conv-agy-fallback")

	target, err := f.Target("conv-agy-fallback")
	if err != nil {
		t.Fatal(err)
	}
	if target.Env.PermissionMode != "auto" {
		t.Fatalf("default antigravity PermissionMode = %q, want auto", target.Env.PermissionMode)
	}
	r := target.Runtime.(*Runtime)

	var (
		mu         sync.Mutex
		gotMode    string
		gotAvail   []string
		gotModeCh  = make(chan struct{}, 1)
		gotAvailCh = make(chan struct{}, 1)
	)
	r.SetModeHandler(func(mode string) {
		mu.Lock()
		gotMode = mode
		mu.Unlock()
		select {
		case gotModeCh <- struct{}{}:
		default:
		}
	})
	r.SetAvailableModesHandler(func(modes []string) {
		mu.Lock()
		gotAvail = append([]string(nil), modes...)
		mu.Unlock()
		select {
		case gotAvailCh <- struct{}{}:
		default:
		}
	})

	rec := r.Recover(context.Background(), cr.RecoveryRequest{
		Token: cr.AttemptToken{ConversationID: "conv-agy-fallback", AttemptID: "af1", Generation: 1},
	})
	if rec.Kind != cr.RecoveryNew || rec.NativeSessionID == "" {
		t.Fatalf("Recover = %+v, want RecoveryNew", rec)
	}

	select {
	case <-gotAvailCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for availableModes callback")
	}
	select {
	case <-gotModeCh:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for fallback mode callback")
	}

	mu.Lock()
	modeCopy := gotMode
	availCopy := append([]string(nil), gotAvail...)
	mu.Unlock()
	if modeCopy != "acceptEdits" {
		t.Fatalf("fallback emitted mode = %q, want acceptEdits", modeCopy)
	}
	wantAvail := []string{"deny", "ask", "acceptEdits", "auto"}
	if !slices.Equal(availCopy, wantAvail) {
		t.Fatalf("availableModes = %v, want %v", availCopy, wantAvail)
	}

	raw, err := os.ReadFile(modeLog)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Fields(string(raw))
	if !slices.Equal(lines, []string{"auto", "accept-edits"}) {
		t.Fatalf("session/set_mode sequence = %v, want [auto accept-edits]", lines)
	}
}

func TestAntigravityInplaceModelSwitchReusesWarmRuntimeAndEmitsCatalog(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell wrapper fixture")
	}
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cli.ClearLocalAuthCache("")
	t.Cleanup(func() { cli.ClearLocalAuthCache("") })

	dir := t.TempDir()
	proj := filepath.Join(dir, "proj")
	cfg := filepath.Join(dir, "cfg")
	rpcLog := filepath.Join(dir, "rpc.log")
	modelLog := filepath.Join(dir, "set_model.log")
	for _, d := range []string{proj, cfg} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("GO_ACP_HELPER_MODE", "stream_agy")
	t.Setenv("GO_ACP_RPC_LOG", rpcLog)
	t.Setenv("GO_ACP_SET_MODEL_LOG", modelLog)
	wrapper := filepath.Join(dir, "acp-cli")
	script := fmt.Sprintf("#!/bin/sh\nexec %q -test.run=^TestHelperAcpProcess$\n", exe)
	if err := os.WriteFile(wrapper, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}

	var (
		mu           sync.Mutex
		curModel     = "gemini-4-neon"
		curEffort    = "medium"
		emittedCount int
		emittedCh    = make(chan string, 4)
	)
	f := New("antigravity", func(string) (Config, error) {
		mu.Lock()
		m, e := curModel, curEffort
		mu.Unlock()
		return Config{
			BackendID:  "antigravity",
			Executable: wrapper,
			Cwd:        proj,
			ConfigDir:  cfg,
			Model:      m,
			Effort:     e,
			OnModelCatalog: func(backend, _ string, catalog *util.Obj) {
				mu.Lock()
				emittedCount++
				mu.Unlock()
				emittedCh <- backend + ":" + util.Stringify(catalog)
			},
		}, nil
	})
	defer f.Release("conv-agy-inplace")

	t1, err := f.Target("conv-agy-inplace")
	if err != nil {
		t.Fatal(err)
	}
	if t1.Env.Model != "cli-default" || t1.EffectiveModel() != "gemini-4-neon" {
		t.Fatalf("t1 Env.Model=%q EffectiveModel=%q, want cli-default / gemini-4-neon", t1.Env.Model, t1.EffectiveModel())
	}

	r1 := t1.Runtime.(*Runtime)
	runTurn := func(tok cr.AttemptToken, sid string) {
		t.Helper()
		done := make(chan cr.Event, 2)
		sub := r1.Start(context.Background(), cr.RuntimeRequest{
			Token:           tok,
			NativeSessionID: sid,
			Plan:            cr.Plan{ID: "p-" + tok.AttemptID, RequestBody: "hello"},
		}, func(e cr.Event) error {
			if e.Kind == cr.EventCompleted || e.Kind == cr.EventFailed {
				done <- e
			}
			return nil
		})
		if sub.Kind != cr.SubmitAccepted {
			t.Fatalf("Start(%s) = %+v", tok.AttemptID, sub)
		}
		select {
		case last := <-done:
			if last.Kind != cr.EventCompleted {
				t.Fatalf("Start(%s) terminal = %+v, want EventCompleted", tok.AttemptID, last)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("Start(%s) timed out waiting for EventCompleted", tok.AttemptID)
		}
	}

	tok1 := cr.AttemptToken{ConversationID: "conv-agy-inplace", AttemptID: "a1", Generation: 1}
	rec1 := r1.Recover(context.Background(), cr.RecoveryRequest{Token: tok1})
	if rec1.Kind != cr.RecoveryNew || rec1.NativeSessionID == "" {
		t.Fatalf("rec1 = %+v, want RecoveryNew", rec1)
	}

	select {
	case msg := <-emittedCh:
		if !strings.HasPrefix(msg, "antigravity:") || !strings.Contains(msg, `"gemini-4-neon"`) {
			t.Fatalf("unexpected OnModelCatalog payload: %s", msg)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for OnModelCatalog callback")
	}
	runTurn(tok1, rec1.NativeSessionID)

	// 同会话切换到同一基础模型的另一思考深度变体：CompatibilityKey 不变，直接复用同一 Runtime。
	mu.Lock()
	curEffort = "high"
	mu.Unlock()
	t2, err := f.Target("conv-agy-inplace")
	if err != nil {
		t.Fatal(err)
	}
	if t2.Identity.Key(t2.Env) != t1.Identity.Key(t1.Env) {
		t.Fatalf("inplace effort switch changed CompatibilityKey")
	}
	if t2.Runtime.(*Runtime) != r1 {
		t.Fatal("expected same cached *Runtime instance for inplace model/effort switch")
	}
	tok2 := cr.AttemptToken{ConversationID: "conv-agy-inplace", AttemptID: "a2", Generation: 2}
	rec2 := r1.Recover(context.Background(), cr.RecoveryRequest{
		Token:    tok2,
		Previous: cr.Binding{ID: "b1", CompatKey: t2.Identity.Key(t2.Env), NativeSessionID: rec1.NativeSessionID, Status: cr.StatusIdle},
	})
	if rec2.Kind != cr.RecoveryResumed || rec2.NativeSessionID != rec1.NativeSessionID {
		t.Fatalf("rec2 = %+v, want warm RecoveryResumed on %q", rec2, rec1.NativeSessionID)
	}
	runTurn(tok2, rec1.NativeSessionID)

	// 切回默认模型（cli-default）：同样原地切回目录默认模型 auto。
	mu.Lock()
	curModel = ""
	curEffort = ""
	mu.Unlock()
	t3, err := f.Target("conv-agy-inplace")
	if err != nil {
		t.Fatal(err)
	}
	if t3.EffectiveModel() != "cli-default" {
		t.Fatalf("t3 EffectiveModel = %q, want cli-default", t3.EffectiveModel())
	}
	tok3 := cr.AttemptToken{ConversationID: "conv-agy-inplace", AttemptID: "a3", Generation: 3}
	rec3 := r1.Recover(context.Background(), cr.RecoveryRequest{
		Token:    tok3,
		Previous: cr.Binding{ID: "b1", CompatKey: t3.Identity.Key(t3.Env), NativeSessionID: rec1.NativeSessionID, Status: cr.StatusIdle},
	})
	if rec3.Kind != cr.RecoveryResumed || rec3.NativeSessionID != rec1.NativeSessionID {
		t.Fatalf("rec3 = %+v, want warm RecoveryResumed on %q", rec3, rec1.NativeSessionID)
	}

	rawRPC, _ := os.ReadFile(rpcLog)
	if initCount := strings.Count(string(rawRPC), `"method":"initialize"`); initCount != 1 {
		t.Fatalf("expected exactly 1 initialize (zero cold restarts), got %d:\n%s", initCount, string(rawRPC))
	}
	rawModels, _ := os.ReadFile(modelLog)
	gotModels := strings.Fields(string(rawModels))
	if !slices.Equal(gotModels, []string{"gemini-4-neon-medium", "gemini-4-neon-high", "auto"}) {
		t.Fatalf("session/set_model log = %v, want [gemini-4-neon-medium gemini-4-neon-high auto]", gotModels)
	}
}
