package reminders

import util "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"

// DateParse 转发至 jsutil.DateParse，保持现有 core/* 调用方兼容。
func DateParse(s string) (float64, bool) { return util.DateParse(s) }
