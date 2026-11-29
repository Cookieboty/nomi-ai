//go:build linux

package sandbox

import (
	"context"
	"fmt"
	"log"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// probeTimeout：可用性探测最多等这么久；超时按「起不来」处理，不阻塞启动
const probeTimeout = 5 * time.Second

// probeArgs：探测用的基础参数，与 BuildBwrapArgs 开头一致（只读根 + 设备 + /proc + 随父进程退出），
// 后面接一个无害命令；能跑起来就说明 bwrap 在本机真能用（不只是装了）
var probeArgs = []string{"--ro-bind", "/", "/", "--dev", "/dev", "--proc", "/proc", "--die-with-parent"}

// runBwrapProbe 跑一次探测命令，返回合并输出与错误；测试里替换掉，不依赖本机是否真有可用的 bwrap
var runBwrapProbe = func(bwrap, trueCmd string, timeout time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, bwrap, append(append([]string{}, probeArgs...), trueCmd)...).CombinedOutput()
	if ctx.Err() != nil {
		return string(out), fmt.Errorf("probe timed out after %s", timeout)
	}
	return string(out), err
}

var (
	supportedOnce sync.Once
	supported     bool
	// unsupportedReason：探测失败的原因（没装 bwrap / 起不来），供测试与日志说明
	unsupportedReason string
)

var permsOnce sync.Once
var permsOK bool

func init() {
	bwrapHasPerms = func() bool {
		permsOnce.Do(func() {
			p := bwrapPath()
			if p == "" {
				return
			}
			out, _ := exec.Command(p, "--help").CombinedOutput()
			permsOK = strings.Contains(string(out), "--perms")
		})
		return permsOK
	}
}

func bwrapPath() string {
	p, err := exec.LookPath("bwrap")
	if err != nil {
		return ""
	}
	return p
}

func platformSupported() bool {
	supportedOnce.Do(func() { supported, unsupportedReason = probeBwrap() })
	return supported
}

// probeBwrap：bwrap 在 PATH 上、并且用基础参数真能跑起来才算支持。
// Ubuntu 23.10+ 默认 kernel.apparmor_restrict_unprivileged_userns=1，非特权 bwrap 起不来
// （bwrap: setting up uid map: Permission denied，退出码 1）；这种时候必须当作不支持，
// 退回无沙箱的逐项确认策略（docs/development/security.md），而不是把所有 CLI 会话包进一个起不来的沙箱。
func probeBwrap() (ok bool, reason string) {
	bw := bwrapPath()
	if bw == "" {
		return false, "bwrap not found in PATH"
	}
	trueCmd := truePath()
	if trueCmd == "" {
		trueCmd = "true"
	}
	out, err := runBwrapProbe(bw, trueCmd, probeTimeout)
	if err == nil {
		return true, ""
	}
	reason = fmt.Sprintf("%s %v: %s", bw, err, strings.TrimSpace(out))
	log.Printf("[sandbox] Linux bwrap is installed but cannot start (%s); running CLI sessions without a system FS sandbox and confirming each command (see docs/development/security.md)", reason)
	return false, reason
}

// truePath：探测用的无害命令 `true` 的绝对路径（与 bwrap 同一套 PATH 查找）
func truePath() string {
	if p, err := exec.LookPath("true"); err == nil {
		return p
	}
	for _, p := range []string{"/usr/bin/true", "/bin/true"} {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p
		}
	}
	return ""
}

// WrapSpec 在 Linux 下当 bwrap 可用（与 Supported() 同一判断）时将命令包装进 bubblewrap 命名空间沙箱。
// 调用方（harness/sandbox.go 的 sandboxSpec）已按 SandboxActive / Supported 判断；这里再判一次，
// 保证 bwrap 装了但起不来时任何调用方都不会被包进一个必然失败的沙箱。
func WrapSpec(file string, args []string, s Spec) (string, []string) {
	if !platformSupported() {
		return file, args
	}
	return bwrapPath(), BuildBwrapArgs(s, file, args)
}
