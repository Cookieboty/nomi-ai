package shellhandlers

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
)

func sanitizeConversationExportName(raw, format string) string {
	base := filepath.Base(strings.TrimSpace(raw))
	var b strings.Builder
	b.Grow(len(base))
	for _, r := range base {
		switch {
		case r < 0x20 || r == 0x7f:
			b.WriteByte('-')
		case strings.ContainsRune(`/\:*?"<>|`, r):
			b.WriteByte('-')
		default:
			b.WriteRune(r)
		}
	}
	cleaned := strings.Trim(strings.TrimSpace(b.String()), ".")
	if cleaned == "" {
		cleaned = "conversation"
	}
	ext := "." + format
	lower := strings.ToLower(cleaned)
	switch {
	case strings.HasSuffix(lower, ".md") && format == gen.ConversationsExportFileInputFormatJson:
		cleaned = strings.TrimSuffix(cleaned, cleaned[len(cleaned)-3:]) + ext
	case strings.HasSuffix(lower, ".json") && format == gen.ConversationsExportFileInputFormatMd:
		cleaned = strings.TrimSuffix(cleaned, cleaned[len(cleaned)-5:]) + ext
	case !strings.HasSuffix(lower, ext):
		cleaned += ext
	}
	return cleaned
}

// installConversationExport 注册 conversations.exportFile（通过系统保存框导出单个会话内容）。
func installConversationExport(r *contract.Router, dlg ThemeDialogs) {
	contract.CallTyped(r, gen.ProcConversationsExportFile, func(_ context.Context, _ contract.Caller, in gen.ConversationsExportFileInputT) (gen.ConversationsExportFileOutputT, error) {
		if dlg.SaveFile == nil {
			return gen.ConversationsExportFileOutputT{}, &contract.Error{Code: "UNAVAILABLE", Message: "no file dialog"}
		}
		var filterName string
		var exts []string
		switch in.Format {
		case gen.ConversationsExportFileInputFormatMd:
			filterName = "Markdown"
			exts = []string{"md"}
		case gen.ConversationsExportFileInputFormatJson:
			filterName = "JSON"
			exts = []string{"json"}
		default:
			return gen.ConversationsExportFileOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "unsupported export format"}
		}
		fileName := sanitizeConversationExportName(in.DefaultName, in.Format)
		path, err := dlg.SaveFile(i18n.T("electron.common.export-conversation"), fileName, filterName, exts)
		if err != nil {
			return gen.ConversationsExportFileOutputT{}, err
		}
		if path == "" {
			return gen.ConversationsExportFileOutputT{Ok: false}, nil
		}
		if err := os.WriteFile(path, []byte(in.Content), 0o600); err != nil {
			return gen.ConversationsExportFileOutputT{}, err
		}
		return gen.ConversationsExportFileOutputT{Ok: true, Path: &path}, nil
	})
}
