package usage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

const sampleAntigravityUsageJSON = `{
  "conversation_id": "",
  "status": "SUCCESS",
  "response": "Gemini Models\tWeekly Limit Remaining\t99%\t2026-12-08T06:12:33Z\nGemini Models\tFive Hour Limit Remaining\t96%\t2026-12-01T11:12:33Z\nClaude and GPT models\tWeekly Limit Remaining\t50%\t2026-12-07T07:44:47Z\nClaude and GPT models\tFive Hour Limit Remaining\t100%\t1970-01-01T00:00:00Z\n",
  "duration_seconds": 0,
  "num_turns": 0,
  "usage": {"input_tokens": 0, "output_tokens": 0, "thinking_tokens": 0, "cache_read_tokens": 0, "total_tokens": 0},
  "command": {
    "name": "usage",
    "data": {
      "groups": [
        {
          "name": "Gemini Models",
          "buckets": [
            {
              "id": "gemini-weekly",
              "name": "Weekly Limit Remaining",
              "window": "weekly",
              "remaining_fraction": 0.99,
              "reset_time": "2026-12-08T06:12:33Z"
            },
            {
              "id": "gemini-5h",
              "name": "Five Hour Limit Remaining",
              "window": "5h",
              "remaining_fraction": 0.96,
              "reset_time": "2026-12-01T11:12:33Z"
            }
          ]
        },
        {
          "name": "Claude and GPT models",
          "buckets": [
            {
              "id": "3p-weekly",
              "name": "Weekly Limit Remaining",
              "window": "weekly",
              "remaining_fraction": 0.5,
              "reset_time": "2026-12-07T07:44:47Z"
            },
            {
              "id": "3p-5h",
              "name": "Five Hour Limit Remaining",
              "window": "5h",
              "remaining_fraction": 1,
              "reset_time": "1970-01-01T00:00:00Z"
            }
          ]
        }
      ]
    }
  }
}`

func TestParseAntigravityUsageResult(t *testing.T) {
	p := ParseAntigravityUsageResult(sampleAntigravityUsageJSON, 1796100000000)
	if p.Denied || p.IsError || p.Unsupported {
		t.Fatalf("unexpected error flags: %+v", p)
	}
	if len(p.Windows) != 4 {
		t.Fatalf("got %d windows, want 4: %+v", len(p.Windows), p.Windows)
	}
	wantIDs := []string{"gemini-5h", "gemini-weekly", "3p-5h", "3p-weekly"}
	wantUsed := []float64{4, 1, 0, 50}
	wantMins := []float64{300, 10080, 300, 10080}
	for i, w := range p.Windows {
		if w.ID != wantIDs[i] {
			t.Errorf("window[%d].ID = %q, want %q", i, w.ID, wantIDs[i])
		}
		if w.UsedPercent != wantUsed[i] {
			t.Errorf("window[%d].UsedPercent = %v, want %v", i, w.UsedPercent, wantUsed[i])
		}
		if w.WindowMinutes == nil || *w.WindowMinutes != wantMins[i] {
			t.Errorf("window[%d].WindowMinutes = %v, want %v", i, w.WindowMinutes, wantMins[i])
		}
	}
	if p.Windows[0].ResetAt == nil || *p.Windows[0].ResetAt <= agyMinValidResetMs {
		t.Errorf("gemini-5h should keep valid resetAt, got %v", p.Windows[0].ResetAt)
	}
	if p.Windows[2].ResetAt != nil {
		t.Errorf("3p-5h epoch 0 reset_time should be omitted, got %v", *p.Windows[2].ResetAt)
	}
}

func TestParseAntigravityUsageResultEdgeCases(t *testing.T) {
	if p := ParseAntigravityUsageResult(`{"status":"ERROR","response":"Authentication required: please log in"}`, 0); !p.Denied {
		t.Fatalf("expected Denied=true, got %+v", p)
	}
	if p := ParseAntigravityUsageResult("unknown flag: --output-format", 0); !p.Unsupported {
		t.Fatalf("expected Unsupported=true, got %+v", p)
	}
	if p := ParseAntigravityUsageResult(`{"status":"ERROR","error":{"message":"network error"}}`, 0); !p.IsError || p.Denied || p.Unsupported {
		t.Fatalf("expected IsError=true, got %+v", p)
	}
	tsv := `{"status":"SUCCESS","response":"Gemini Models\tWeekly Limit Remaining\t80%\t2026-12-08T00:00:00Z\nGemini Models\tFive Hour Limit Remaining\t90%\t2026-12-01T12:00:00Z\nClaude and GPT models\tFive Hour Limit Remaining\t100%\t1970-01-01T00:00:00Z\n","command":{"name":"usage"}}`
	p := ParseAntigravityUsageResult(tsv, 0)
	if len(p.Windows) != 3 || p.Windows[0].ID != "gemini-5h" || p.Windows[0].UsedPercent != 10 {
		t.Fatalf("unexpected TSV fallback parse: %+v", p)
	}
}

func TestAntigravityUsageFetcherOutcomes(t *testing.T) {
	now := float64(1796100000000)
	zero := 0
	one := 1

	f := NewAntigravityUsageFetcher(AntigravityFetcherDeps{
		ResolveBin: func() (string, bool) { return "/usr/local/bin/agy", true },
		Now:        func() float64 { return now },
		TmpRoot:    t.TempDir(),
		Run: func(cmd string, args []string, _ RunOptions) (RunResult, error) {
			return RunResult{Stdout: sampleAntigravityUsageJSON, Code: &zero}, nil
		},
	})
	out, err := f.Fetch()
	if err != nil || out.Kind != "ok" || out.Reading == nil || out.Reading.Origin != "antigravity-usage" || len(out.Reading.Windows) != 4 {
		t.Fatalf("Fetch ok failed: out=%+v err=%v", out, err)
	}

	fTimeout := NewAntigravityUsageFetcher(AntigravityFetcherDeps{
		ResolveBin: func() (string, bool) { return "/usr/local/bin/agy", true },
		TmpRoot:    t.TempDir(),
		Run: func(string, []string, RunOptions) (RunResult, error) {
			return RunResult{}, &ProcessFailure{Kind: "timeout"}
		},
	})
	if out, err := fTimeout.Fetch(); err != nil || out.Kind != "transient" || out.Reason != "timeout" {
		t.Fatalf("expected timeout transient, got %+v err=%v", out, err)
	}

	fDenied := NewAntigravityUsageFetcher(AntigravityFetcherDeps{
		ResolveBin: func() (string, bool) { return "/usr/local/bin/agy", true },
		TmpRoot:    t.TempDir(),
		Run: func(string, []string, RunOptions) (RunResult, error) {
			return RunResult{Stdout: `{"status":"ERROR","response":"Not logged in"}`, Code: &one}, nil
		},
	})
	if out, err := fDenied.Fetch(); err != nil || out.Kind != "auth" || out.Reason != "denied" {
		t.Fatalf("expected auth denied, got %+v err=%v", out, err)
	}

	fUnsup := NewAntigravityUsageFetcher(AntigravityFetcherDeps{
		ResolveBin: func() (string, bool) { return "/usr/local/bin/agy", true },
		TmpRoot:    t.TempDir(),
		Run: func(string, []string, RunOptions) (RunResult, error) {
			return RunResult{Stdout: "flag provided but not defined: -output-format", Code: &one}, nil
		},
	})
	if out, err := fUnsup.Fetch(); err != nil || out.Kind != "transient" || out.Reason != "unsupported" || !fUnsup.IsUnsupported() {
		t.Fatalf("expected unsupported, got %+v err=%v", out, err)
	}
}

func TestUsageServiceAntigravityQuotaLifecycle(t *testing.T) {
	home := t.TempDir()
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyDir, "settings.json"), []byte(`{"authType":"oauth-personal"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	now := float64(1796100000000)
	zero := 0
	var scanZero float64
	calls := 0

	makeSvc := func() *UsageService {
		return NewUsageService(ServiceDeps{
			Root:   root,
			Home:   &home,
			Logger: nopLogger{},
			Now:    func() float64 { return now },
			ScanMs: &scanZero,
			Env:    util.NewObj(),
			AntigravityUsage: &AntigravityFetcherDeps{
				ResolveBin: func() (string, bool) { return "/usr/local/bin/agy", true },
				Now:        func() float64 { return now },
				TmpRoot:    t.TempDir(),
				Run: func(string, []string, RunOptions) (RunResult, error) {
					calls++
					return RunResult{Stdout: sampleAntigravityUsageJSON, Code: &zero}, nil
				},
			},
		})
	}

	s := makeSvc()
	defer s.Stop()

	rep, err := s.RefreshQuota("antigravity")
	if err != nil {
		t.Fatalf("RefreshQuota error: %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls = %d, want 1", calls)
	}
	if len(rep.Tools) != 1 || rep.Tools[0].id != "antigravity" || rep.Tools[0].r.State != "ok" {
		t.Fatalf("unexpected refresh report tools: %+v", rep.Tools)
	}
	var found *QuotaEntry
	for i := range rep.Entries {
		if rep.Entries[i].ID == "antigravity" {
			found = &rep.Entries[i]
			break
		}
	}
	if found == nil || found.Status != "ok" || found.Origin != "antigravity-usage" || len(found.Windows) != 4 {
		t.Fatalf("unexpected antigravity quota entry: %+v", found)
	}

	// 验证重启后可从 quota.json 恢复
	s2 := makeSvc()
	defer s2.Stop()
	entries2, err := s2.QuotaView()
	if err != nil {
		t.Fatal(err)
	}
	var restored *QuotaEntry
	for i := range entries2 {
		if entries2[i].ID == "antigravity" {
			restored = &entries2[i]
			break
		}
	}
	if restored == nil || restored.Status != "ok" || len(restored.Windows) != 4 {
		t.Fatalf("restored antigravity entry mismatch: %+v", restored)
	}

	// 退出登录后立即清空缓存
	s2.ForgetAccountQuota("antigravity")
	if s2.antigravityCache.Get() != nil {
		t.Fatal("antigravityCache must be cleared after ForgetAccountQuota")
	}
}

func TestAntigravityAuthFromConfig(t *testing.T) {
	home := t.TempDir()
	if got := AntigravityAuthFromConfig(home, util.NewObj()); got != "" {
		t.Fatalf("empty dir should return empty auth, got %q", got)
	}
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyDir, "settings.json"), []byte(`{"authType":"gemini-api-key"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := AntigravityAuthFromConfig(home, util.NewObj()); got != AuthAPI {
		t.Fatalf("gemini-api-key should return %q, got %q", AuthAPI, got)
	}
	if err := os.WriteFile(filepath.Join(agyDir, "settings.json"), []byte(`{"theme":"dark"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := AntigravityAuthFromConfig(home, util.NewObj()); got != AuthSubscription {
		t.Fatalf("settings.json presence should default to %q, got %q", AuthSubscription, got)
	}
}

func TestUsageServiceAntigravityNoOfficialAccountPanicAndCache(t *testing.T) {
	home := t.TempDir()
	agyDir := filepath.Join(home, ".gemini", "antigravity-cli")
	if err := os.MkdirAll(agyDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agyDir, "settings.json"), []byte(`{"authType":"oauth-personal"}`), 0o600); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	now := float64(1796100000000)
	zero := 0
	var scanZero float64
	calls := 0

	makeSvc := func() *UsageService {
		return NewUsageService(ServiceDeps{
			Root:   root,
			Home:   &home,
			Logger: nopLogger{},
			Now:    func() float64 { return now },
			ScanMs: &scanZero,
			Env:    util.NewObj(),
			// 模拟桌面真实接线：未拦住 !WithAccounts 时 AccountEnv 会 panic("Cannot read properties of undefined (reading 'filter')")
			OfficialAccount: func(kind string, prepare bool) (*OfficialAccount, error) {
				return &OfficialAccount{Args: []string{}}, nil
			},
			AccountEnv: func(kind string, base *util.Obj, dir *string) *util.Obj {
				if kind != "claude" && kind != "codex" && kind != "grok" {
					panic("Cannot read properties of undefined (reading 'filter')")
				}
				return base
			},
			AntigravityUsage: &AntigravityFetcherDeps{
				ResolveBin: func() (string, bool) { return "/usr/local/bin/agy", true },
				Now:        func() float64 { return now },
				TmpRoot:    t.TempDir(),
				Run: func(string, []string, RunOptions) (RunResult, error) {
					calls++
					return RunResult{Stdout: sampleAntigravityUsageJSON, Code: &zero}, nil
				},
			},
		})
	}

	s := makeSvc()
	defer s.Stop()

	// QuotaView 绝不 panic
	if _, err := s.QuotaView(); err != nil {
		t.Fatalf("QuotaView error: %v", err)
	}
	// 首次拉取成功并落盘
	rep1, err := s.RefreshQuota("antigravity")
	if err != nil {
		t.Fatalf("RefreshQuota error: %v", err)
	}
	if calls != 1 || len(rep1.Tools) != 1 || rep1.Tools[0].r.State != "ok" {
		t.Fatalf("unexpected first refresh: calls=%d tools=%+v", calls, rep1.Tools)
	}
	// 5 分钟内再次刷新直接命中缓存，不拉起 agy CLI
	rep2, err := s.RefreshQuota("antigravity")
	if err != nil {
		t.Fatalf("second RefreshQuota error: %v", err)
	}
	if calls != 1 || len(rep2.Tools) != 1 || rep2.Tools[0].r.State != "fresh-local" {
		t.Fatalf("expected fresh-local cache hit, calls=%d tools=%+v", calls, rep2.Tools)
	}
	// 模拟应用重启：新实例从 quota.json 直接恢复 4 个额度窗口
	s2 := makeSvc()
	defer s2.Stop()
	entries, err := s2.QuotaView()
	if err != nil {
		t.Fatalf("restarted QuotaView error: %v", err)
	}
	var restored *QuotaEntry
	for i := range entries {
		if entries[i].ID == "antigravity" {
			restored = &entries[i]
			break
		}
	}
	if restored == nil || restored.Status != "ok" || len(restored.Windows) != 4 {
		t.Fatalf("expected restored antigravity quota with 4 windows, got %+v", restored)
	}
}
