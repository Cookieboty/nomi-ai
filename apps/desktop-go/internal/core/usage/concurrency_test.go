package usage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestRunLimitedHelperProcess(t *testing.T) {
	mode := os.Getenv("NOMI_TEST_RUN_LIMITED")
	if mode == "" {
		return
	}
	switch mode {
	case "short":
		fmt.Print("hello-stdout")
		os.Exit(0)
	case "limit":
		fmt.Print("0123456789abcdef")
		os.Exit(0)
	case "sleep":
		time.Sleep(5 * time.Second)
		os.Exit(0)
	}
}

func TestRunLimitedRawCallbacks(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	envWith := func(mode string) *util.Obj {
		e := ProcessEnv()
		e.Set("NOMI_TEST_RUN_LIMITED", mode)
		return e
	}

	// 极短命子进程并发执行多次，验证 Setup + RawCallbacks 不漏收首包 stdout
	var wg sync.WaitGroup
	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, err := RunLimited(exe, []string{"-test.run=^TestRunLimitedHelperProcess$"}, RunOptions{
				Env: envWith("short"), TimeoutMs: 5000, MaxBytes: StdoutLimit,
			})
			if err != nil {
				t.Errorf("short run failed: %v", err)
				return
			}
			if res.Code == nil || *res.Code != 0 || res.Stdout != "hello-stdout" {
				t.Errorf("unexpected result: code=%v stdout=%q", res.Code, res.Stdout)
			}
		}()
	}
	wg.Wait()

	// 输出超限
	_, err = RunLimited(exe, []string{"-test.run=^TestRunLimitedHelperProcess$"}, RunOptions{
		Env: envWith("limit"), TimeoutMs: 5000, MaxBytes: 8,
	})
	var pf *ProcessFailure
	if !errors.As(err, &pf) || pf.Kind != "output-limit" {
		t.Fatalf("expected output-limit, got %v", err)
	}

	// 超时
	_, err = RunLimited(exe, []string{"-test.run=^TestRunLimitedHelperProcess$"}, RunOptions{
		Env: envWith("sleep"), TimeoutMs: 80, MaxBytes: StdoutLimit,
	})
	if !errors.As(err, &pf) || pf.Kind != "timeout" {
		t.Fatalf("expected timeout, got %v", err)
	}
}

func TestQuotaCacheSingleflightAndCallbackNoDeadlock(t *testing.T) {
	now := 1_700_000_000_000.0
	c := NewIdentityQuotaCache(func() float64 { return now }, 60_000)
	c.SetOnChange(func() {
		// 模拟 UsageService.saveQuota 在 onChange 内反查 Snapshot/CurrentIdentity，确认不死锁
		_ = c.Snapshot()
		_ = c.CurrentIdentity()
	})

	var loads atomic.Int32
	gate := make(chan struct{})
	const workers = 6
	results := make([]RefreshResult, workers)
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := c.Refresh(nil, func() (FetchOutcome, error) {
				loads.Add(1)
				<-gate
				return FetchOutcome{
					Kind:    "ok",
					Reading: &QuotaReading{Windows: []QuotaWindow{{ID: "five_hour", UsedPercent: 25}}, UpdatedAt: now},
				}, nil
			})
			if err != nil {
				t.Errorf("unexpected err: %v", err)
			}
			results[idx] = res
		}(i)
	}
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()

	if loads.Load() != 1 {
		t.Fatalf("expected singleflight 1 load, got %d", loads.Load())
	}
	for i, r := range results {
		if r.State != "ok" {
			t.Fatalf("worker %d got state %q", i, r.State)
		}
	}
}

func TestAuthModeDetectorSingleflightAndKnownCallback(t *testing.T) {
	home := t.TempDir()
	var runs atomic.Int32
	gate := make(chan struct{})
	d := NewAuthModeDetector(AuthDeps{
		Home:      home,
		Env:       util.NewObj(),
		PreferCli: func(string) bool { return true },
		Run: func(string) (string, bool) {
			runs.Add(1)
			<-gate
			return launcherAuthJSON, true
		},
	})
	d.SetOnKnownChange(func() {
		_ = d.KnownSnapshot()
	})

	const workers = 5
	var wg sync.WaitGroup
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			info, err := d.DetectFull("claude")
			if err != nil || info.Mode != AuthSubscription {
				t.Errorf("unexpected detect result: %+v err=%v", info, err)
			}
		}()
	}
	time.Sleep(20 * time.Millisecond)
	close(gate)
	wg.Wait()

	if runs.Load() != 1 {
		t.Fatalf("expected singleflight 1 probe, got %d", runs.Load())
	}
	if d.KnownSnapshot().Get("claude") == nil {
		t.Fatal("expected known snapshot to include claude")
	}
}

func TestUsageServiceConcurrentRace(t *testing.T) {
	home, root := t.TempDir(), t.TempDir()
	zero := float64(0)
	s := NewUsageService(ServiceDeps{
		Root:   filepath.Join(root, "usage"),
		Home:   &home,
		Logger: nopLogger{},
		ScanMs: &zero,
		Now:    func() float64 { return 1_793_507_700_000 },
		Publish: func(string, any) {
		},
		PreferCliAuth: func(string) bool { return true },
		AuthRun:       func(string) (string, bool) { return launcherAuthJSON, true },
		ClaudeUsage: &ClaudeFetcherDeps{
			ResolveBin: func() (string, bool) { return "claude", true },
			Run: func(string, []string, RunOptions) (RunResult, error) {
				code := 0
				return RunResult{
					Code:   &code,
					Stdout: `{"local_command":"usage","num_turns":0,"result":"Current session: 10% used"}`,
				}, nil
			},
		},
	})
	t.Cleanup(s.Stop)

	var wg sync.WaitGroup
	for i := 0; i < 6; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 10; j++ {
				s.Record(UsageInput{
					Ts:           1_793_507_650_000 + float64(id*100+j),
					Source:       "nomi",
					Via:          "chat",
					Model:        "claude-sonnet-4-6",
					PromptTokens: 100,
					OutputTokens: 20,
					Session:      fmt.Sprintf("s-%d", id),
				})
				_, _ = s.ReadState()
				_, _ = s.ReadHeatmap()
				_, _ = s.ReadQuery("7d")
				_, _ = s.QuotaViewed()
				if j%5 == 0 {
					_, _ = s.RefreshQuota("claude")
				}
			}
		}(i)
	}
	wg.Wait()
}
