// Nomi 桌面应用入口壳（仅嵌入只读视图资源并注入 Wails v3 外壳，装配逻辑位于 internal/bootstrap）。
package main

import (
	"embed"
	"log"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/bootstrap"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/shell/wailsshell"
)

//go:embed all:frontend/dist
var dist embed.FS

func main() {
	if err := bootstrap.Run(bootstrap.Options{
		Dist:     dist,
		NewShell: func(cfg shell.Config) shell.Shell { return wailsshell.New(cfg) },
	}); err != nil {
		log.Fatal(err)
	}
}
