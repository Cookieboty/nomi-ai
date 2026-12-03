package closepolicy

import (
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/startup"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
)

func TestDecideOnUserClose(t *testing.T) {
	for _, tc := range []struct {
		name      string
		kind      shell.WindowKind
		closeMain string
		want      bool
	}{
		// 关掉桌面角色窗口 = 收起桌面角色：进程、手机控制服务、正在跑的 agent 都留着
		{"mascot + closeMain=hide", shell.Mascot, startup.DefaultCloseMain, false},
		{"mascot + closeMain=quit", shell.Mascot, "quit", false},
		{"mascot + closeMain 空（旧配置）", shell.Mascot, "", false},
		// 主界面：默认 hide 不退出；用户明确选了 quit 才退出（不变）
		{"chat + closeMain=hide", shell.Chat, startup.DefaultCloseMain, false},
		{"chat + closeMain=quit", shell.Chat, "quit", true},
		// 其它窗口
		{"island", shell.Island, "quit", false},
		{"island + hide", shell.Island, startup.DefaultCloseMain, false},
		{"未知窗口", shell.WindowKind("detached"), "quit", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := DecideOnUserClose(tc.kind, tc.closeMain); got != tc.want {
				t.Fatalf("DecideOnUserClose(%q, %q) = %v, want %v", tc.kind, tc.closeMain, got, tc.want)
			}
		})
	}
}

// 默认偏好就是 hide：关掉主界面同样不退出（「只关闭主界面，诺米和托盘继续运行」）
func TestDefaultCloseMainDoesNotQuit(t *testing.T) {
	if startup.DefaultCloseMain != "hide" {
		t.Fatalf("startup.DefaultCloseMain = %q, want hide", startup.DefaultCloseMain)
	}
	if DecideOnUserClose(shell.Chat, startup.DefaultCloseMain) {
		t.Fatal("closing the main window with the default preference must not quit")
	}
}
