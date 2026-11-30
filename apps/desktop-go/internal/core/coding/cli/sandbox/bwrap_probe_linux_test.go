//go:build linux

package sandbox

import (
	"errors"
	"os"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

// withProbe 临时替换探测命令并让 Supported() 的 sync.Once 缓存失效；
// 测试结束后恢复原函数、清掉缓存，不污染同包其它测试。
func withProbe(t *testing.T, fn func(bwrap, trueCmd string, timeout time.Duration) (string, error)) {
	t.Helper()
	orig := runBwrapProbe
	runBwrapProbe = fn
	supportedOnce = sync.Once{}
	resetSupported()
	t.Cleanup(func() {
		runBwrapProbe = orig
		supportedOnce = sync.Once{}
		resetSupported()
	})
}

func resetSupported() {
	supported = false
	unsupportedReason = ""
}

func writeExecutable(t *testing.T, path, body string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		t.Fatal(err)
	}
}

// 本机装没装 bwrap 都一样：PATH 只有测试自己造的目录，探测命令本身也被替换
func TestProbeBwrapNotFound(t *testing.T) {
	t.Setenv("PATH", t.TempDir())
	called := false
	withProbe(t, func(string, string, time.Duration) (string, error) {
		called = true
		return "", nil
	})

	if ok, reason := probeBwrap(); ok {
		t.Fatalf("bwrap missing from PATH must be unsupported, reason %q", reason)
	} else if !strings.Contains(reason, "not found") {
		t.Fatalf("reason should say bwrap was not found, got %q", reason)
	}
	if called {
		t.Fatal("probe command must not run when bwrap is not found")
	}
	if Supported() {
		t.Fatal("Supported() must be false when bwrap is not found")
	}
	file, args := WrapSpec("/bin/true", []string{"x"}, Spec{})
	if file != "/bin/true" || len(args) != 1 || args[0] != "x" {
		t.Fatalf("WrapSpec must pass through when bwrap is missing, got %s %v", file, args)
	}
}

// 模拟 Ubuntu 24.04：bwrap 在 PATH 上，但一跑就 `bwrap: setting up uid map: Permission denied` 退出 1
func TestProbeBwrapFailsPermissionDenied(t *testing.T) {
	dir := t.TempDir()
	writeExecutable(t, dir+"/bwrap", "#!/bin/sh\n> \"$0.args\"\nfor a in \"$@\"; do printf '%s\\n' \"$a\" >> \"$0.args\"; done\necho 'bwrap: setting up uid map: Permission denied' >&2\nexit 1\n")
	t.Setenv("PATH", dir)
	withProbe(t, runBwrapProbe)

	if ok, reason := probeBwrap(); ok {
		t.Fatalf("bwrap that cannot start must be unsupported, reason %q", reason)
	} else if !strings.Contains(reason, "uid map") || !strings.Contains(reason, "Permission denied") {
		t.Fatalf("reason should carry bwrap's stderr, got %q", reason)
	}
	raw, err := os.ReadFile(dir + "/bwrap.args")
	if err != nil {
		t.Fatalf("probe did not run bwrap: %v", err)
	}
	got := strings.Fields(string(raw))
	if want := append(append([]string{}, probeArgs...), truePath()); strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("probe args = %v, want base args %v + a harmless command", got, probeArgs)
	}
	if Supported() {
		t.Fatal("Supported() must be false when the probe fails")
	}
	file, args := WrapSpec("/bin/true", []string{"x"}, Spec{})
	if file != "/bin/true" || len(args) != 1 || args[0] != "x" {
		t.Fatalf("WrapSpec must pass through when the probe fails, got %s %v", file, args)
	}
}

func TestProbeBwrapSuccess(t *testing.T) {
	dir := t.TempDir()
	writeExecutable(t, dir+"/bwrap", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", dir)

	var gotBwrap, gotCmd string
	var gotTimeout time.Duration
	withProbe(t, func(bwrap, trueCmd string, timeout time.Duration) (string, error) {
		gotBwrap, gotCmd, gotTimeout = bwrap, trueCmd, timeout
		return "", nil
	})

	if Supported() != true {
		t.Fatalf("working bwrap must be supported, reason %q", unsupportedReason)
	}
	if gotBwrap != dir+"/bwrap" {
		t.Fatalf("probe should run the bwrap found on PATH, got %q", gotBwrap)
	}
	if gotCmd == "" || !strings.HasSuffix(gotCmd, "true") {
		t.Fatalf("probe should run a harmless `true`, got %q", gotCmd)
	}
	if gotTimeout <= 0 || gotTimeout > 5*time.Second {
		t.Fatalf("probe timeout = %s, want > 0 and <= 5s", gotTimeout)
	}
	// 支持时和 BuildBwrapArgs 的结果一致（可信文件，不算机密）
	const trusted = "/opt/nomi-test/llm-not-a-secret.txt"
	file, args := WrapSpec(trusted, []string{"--version"}, Spec{})
	if file != dir+"/bwrap" {
		t.Fatalf("WrapSpec should use bwrap when supported, got %q", file)
	}
	if want := BuildBwrapArgs(Spec{}, trusted, []string{"--version"}); strings.Join(args, " ") != strings.Join(want, " ") {
		t.Fatalf("WrapSpec args = %v, want BuildBwrapArgs %v", args, want)
	}
}

// 探测超时按起不来处理
func TestProbeBwrapTimeoutIsUnsupported(t *testing.T) {
	dir := t.TempDir()
	writeExecutable(t, dir+"/bwrap", "#!/bin/sh\nexit 0\n")
	t.Setenv("PATH", dir)
	withProbe(t, func(string, string, time.Duration) (string, error) {
		return "", errors.New("probe timed out after 5s")
	})
	if Supported() {
		t.Fatal("timed-out probe must be unsupported")
	}
}

// CI 上不让沙箱测试静默 skip：NOMI_REQUIRE_LINUX_SANDBOX=1 时 bwrap 必须真能用，否则红（带探测失败原因）
func TestRequireLinuxSandbox(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("Linux-only")
	}
	if os.Getenv("NOMI_REQUIRE_LINUX_SANDBOX") != "1" {
		t.Skip("set NOMI_REQUIRE_LINUX_SANDBOX=1 to require a working bwrap sandbox")
	}
	if !Supported() {
		t.Fatalf("NOMI_REQUIRE_LINUX_SANDBOX=1 but bwrap sandbox is not usable: %s", unsupportedReason)
	}
}
