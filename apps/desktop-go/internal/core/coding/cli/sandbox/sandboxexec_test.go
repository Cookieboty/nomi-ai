package sandbox

import (
	"os"
	"runtime"
	"testing"
)

// requireSandboxExec：直接调 sandbox-exec + Profile 的测试只在 macOS 上跑。
// Linux 上 Supported() 在有 bwrap 时也为 true，但那里没有 sandbox-exec；bwrap 的覆盖见 bwrap_test.go。
func requireSandboxExec(t *testing.T) {
	t.Helper()
	if runtime.GOOS != "darwin" || !Supported() {
		t.Skip("sandbox-exec (macOS) not available")
	}
	if _, err := os.Stat(Exec); err != nil {
		t.Skip("sandbox-exec not available")
	}
}
