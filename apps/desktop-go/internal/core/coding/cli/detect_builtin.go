package cli

import (
	"os"
	"os/exec"
	"path/filepath"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/cliplugins/builtin"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
)

// PreferredBin 返回通过应用内安装记住的 CLI 优先可执行文件路径（若文件不存在则返回空）。
func PreferredBin(kind string) string { return preferredBin(kind) }

// RememberedDirs 返回已记住的 CLI 搜索目录列表副本（如自定义 npm prefix bin 目录）。
func RememberedDirs() []string { return remembered() }

// EnvBin 返回通过 NOMI_<ID>_BIN 环境变量显式指定的合法可执行文件路径（若未设置或不可用则返回空）。
func EnvBin(kind string) string {
	envName := envBin[kind]
	if envName == "" {
		envName = builtin.BinEnv(kind)
	}
	return pickedBin(os.Getenv(envName))
}

// FindBinInDirs 在给定目录列表中按目标平台可执行文件规则查找指定 CLI（只读元数据探测）。
func FindBinInDirs(kind string, dirs []string) string {
	platform := usage.Platform()
	names := fallbackNames(kind)
	for _, dir := range dirs {
		if dir == "" {
			continue
		}
		for _, name := range names {
			p := filepath.Join(dir, name)
			if isProbeCandidate(p, platform) {
				return p
			}
		}
	}
	return ""
}

// DiscoverBuiltinExecutable 按只读元数据顺序查找内置 CLI 可执行文件（不执行 CLI）：
// NOMI_<ID>_BIN → 应用内优先路径(PreferredBin) → PATH(exec.LookPath) → 可选回退 → RememberedDirs。
func DiscoverBuiltinExecutable(kind string, extraFallback func() string) string {
	if e := EnvBin(kind); e != "" {
		return e
	}
	if p := PreferredBin(kind); p != "" {
		return p
	}
	for _, bin := range builtin.Binaries(kind) {
		if bin == "" {
			continue
		}
		if p, err := exec.LookPath(bin); err == nil {
			return p
		}
	}
	if extraFallback != nil {
		if p := extraFallback(); p != "" {
			return p
		}
	}
	return FindBinInDirs(kind, RememberedDirs())
}
