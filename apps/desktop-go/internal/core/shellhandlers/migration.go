package shellhandlers

import (
	"context"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/migrate"
)

// InstallMigration：挂 migration.*：把首启从旧版 Electron localStorage 抽出的
// ai-chat:* 键交给对话窗口导入（#181）
func InstallMigration(r *contract.Router, userData string) {
	contract.CallTyped(r, gen.ProcMigrationChatHistory, func(context.Context, contract.Caller, gen.MigrationChatHistoryInputT) (gen.MigrationChatHistoryOutputT, error) {
		return contract.Transcode[gen.MigrationChatHistoryOutputT](migrate.LoadChatHistory(userData))
	})
}
