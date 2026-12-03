package wailsshell

import (
	"sync"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
)

func TestShouldDeferCreate(t *testing.T) {
	cases := []struct {
		goos    string
		kind    shell.WindowKind
		started bool
		want    bool
	}{
		{"darwin", shell.Chat, false, true},
		{"darwin", shell.Chat, true, false},
		{"darwin", shell.Mascot, false, false},
		{"darwin", shell.Island, false, false},
		{"windows", shell.Chat, false, false},
		{"linux", shell.Chat, false, false},
	}
	for _, tc := range cases {
		if got := shouldDeferCreate(tc.goos, tc.kind, tc.started); got != tc.want {
			t.Fatalf("shouldDeferCreate(%q, %q, %v) = %v, want %v", tc.goos, tc.kind, tc.started, got, tc.want)
		}
	}
}

func TestWebContentRecoveryLimitAndCooldown(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	r := &webContentRecovery{now: func() time.Time { return now }}

	// 首次允许
	attempt, max, ok := r.allow()
	if !ok || attempt != 1 || max != webContentMaxReloads {
		t.Fatalf("first allow = (%d, %d, %v)", attempt, max, ok)
	}
	// 冷却期内拒绝
	now = now.Add(webContentReloadDelay - time.Millisecond)
	if _, _, ok := r.allow(); ok {
		t.Fatal("expected cooldown rejection before delay elapsed")
	}
	// 冷却期后允许第二次
	now = now.Add(time.Millisecond)
	attempt, _, ok = r.allow()
	if !ok || attempt != 2 {
		t.Fatalf("second allow = (%d, %v)", attempt, ok)
	}
	// 达到上限后即使过了冷却期也不再允许
	now = now.Add(10 * time.Minute)
	if _, _, ok := r.allow(); ok {
		t.Fatal("expected rejection after reaching max reload attempts")
	}
}

func TestWebContentRecoveryConcurrent(t *testing.T) {
	now := time.Unix(1_700_000_000, 0)
	var mu sync.Mutex
	r := &webContentRecovery{now: func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}}

	var wg sync.WaitGroup
	var allowedMu sync.Mutex
	allowed := 0
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, ok := r.allow(); ok {
				allowedMu.Lock()
				allowed++
				allowedMu.Unlock()
			}
		}()
	}
	wg.Wait()
	if allowed != 1 {
		t.Fatalf("concurrent calls in same instant allowed %d times, want 1", allowed)
	}
}
