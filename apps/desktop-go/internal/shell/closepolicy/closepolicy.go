// Package closepolicy 是窗口生命周期里的进程级策略：用户关掉某个应用窗口时，整个应用要不要退出。
//
// 只管「退出进程」这一个决定；窗口自己的收起 / 隐藏（例如关掉桌面角色 = showMascot 关掉）不在这里。
// 放在 package main 外面，是为了能用 go test 单独验证：它只依赖 internal/shell，不碰 Wails。
package closepolicy

import "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"

// DecideOnUserClose 判断用户关掉 kind 窗口后是否要退出应用。
//
// 规则：
//   - 桌面角色（mascot）：不退出。关掉桌面角色 = 收起她（startup.showMascot 关掉），
//     手机控制服务与正在跑的 agent 继续运行；托盘和「设置 → 通用 → 启动与窗口」仍能把它打开。
//     （旧行为是关闭桌面角色窗口即退出进程，会连带停掉控制服务和 agent。）
//   - 主界面 + closeMain=quit：退出。closeMain 默认是 hide（「只关闭主界面，诺米和托盘继续运行」），
//     这个偏好由用户在设置里明确选择，保持原样。
//   - 其它窗口（灵动岛、主界面 + closeMain=hide、以后新加的窗口）：不退出。
//
// 事件会按窗口逐个通知，调用方只应在 event == "user-closed" 时调用本函数。
func DecideOnUserClose(k shell.WindowKind, closeMain string) bool {
	return k == shell.Chat && closeMain == "quit"
}
