package desktop

// 命令审核发给辅助模型之前，先把命令、工作目录和用户原文里的凭据 / 密钥和本机主目录打码。
// 打码规则在 internal/secretredact（ACP 权限请求的参数预览也用同一套）。

import (
	"os"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/secretredact"
)

// reviewHome：主目录替换成 ~（测试可改）。空 = 不替换路径。
var reviewHome = func() string {
	h, err := os.UserHomeDir()
	if err != nil || len(h) < 2 {
		return ""
	}
	return h
}()

// RedactReviewSecrets：发出审核请求前的打码（凭据、令牌、主目录路径）。
func RedactReviewSecrets(s string) string {
	if s == "" {
		return s
	}
	out := s
	if home := reviewHome; home != "" {
		out = strings.ReplaceAll(out, home, "~")
	}
	return secretredact.Text(out)
}
