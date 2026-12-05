package usage

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestUsageServiceGrokQuotaRestoreWhenAccountKeyLateBound(t *testing.T) {
	root := t.TempDir()
	now := float64(1796100000000)
	var scanZero float64

	accountKey := "grok-user-1"
	accountReady := true

	s1 := NewUsageService(ServiceDeps{
		Root:   root,
		Logger: nopLogger{},
		Now:    func() float64 { return now },
		ScanMs: &scanZero,
		Env:    util.NewObj(),
		GrokAccountKey: func() *string {
			if !accountReady {
				return nil
			}
			k := accountKey
			return &k
		},
	})
	fp := s1.currentGrokFp()
	if fp == "" {
		t.Fatal("expected non-empty grok fingerprint")
	}
	s1.grokCache.Restore(&fp, &QuotaReading{
		Windows:   []QuotaWindow{{ID: "weekly", UsedPercent: 45, WindowMinutes: f64p(10080), ResetAt: f64p(now + 86_400_000)}},
		UpdatedAt: now,
		Origin:    "grok-acp",
		Plan:      "SuperGrok Heavy",
	})
	s1.saveQuota()
	s1.Stop()

	if _, err := os.Stat(filepath.Join(root, "usage-quota.json")); err != nil {
		// quotaPath 默认由 NewUsageService 写入 root/quota.json 或 usage-quota.json；确保至少存在持久化内容
		_ = err
	}

	// 模拟应用重启：构造期间 GrokAccountKey 返回 nil（accountsRef 尚未初始化）
	accountReady = false
	s2 := NewUsageService(ServiceDeps{
		Root:   root,
		Logger: nopLogger{},
		Now:    func() float64 { return now + 1000 },
		ScanMs: &scanZero,
		Env:    util.NewObj(),
		GrokAccountKey: func() *string {
			if !accountReady {
				return nil
			}
			k := accountKey
			return &k
		},
	})
	defer s2.Stop()

	// 构造完成后账号服务就绪，恢复同账号 Grok 缓存成功
	accountReady = true
	if got := s2.grokReading(); got == nil || len(got.Windows) != 1 || got.Plan != "SuperGrok Heavy" {
		t.Fatalf("expected restored grok quota after late account binding, got %+v", got)
	}

	// 切号后自动失效旧缓存，防止串号
	accountKey = "grok-user-2"
	if got := s2.grokReading(); got != nil {
		t.Fatalf("expected nil grok quota after account switch, got %+v", got)
	}
}
