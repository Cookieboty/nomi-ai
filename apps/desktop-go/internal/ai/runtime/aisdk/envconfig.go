// Package aisdk：基于 internal/ai/llm 的 LLM provider（工具循环、网关字段、流式错误），以及
// envProviderConfig / ENV_PROTOCOL 与选项类型。
package aisdk

import (
	"net/http"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/llm"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/ai/bundleigbase/tools"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
)

// Options：AiSdkLlmProviderOptions 中与配置相关的字段（指针 = 可为 undefined）
type Options struct {
	ID             string
	Protocol       string
	BaseURL        string
	FullURL        *bool
	APIKey         string
	DefaultModel   string
	RequiresAPIKey *bool
	ModelMap       []any
	Thinking       *bool
	UserAgent      string
	// ExactUserAgent：在不改变自定义 UserAgent / Headers 的前提下覆盖最终 HTTP User-Agent（不附带 ai-sdk 后缀）
	ExactUserAgent string
	Headers        any
	// 工具循环 / 网关字段
	MaxSteps          *int
	Receiver          *tools.ToolCallProvider
	ServedModelHeader string
	RedactedHeader    string
	// MaxRetries：AI SDK 自己的失败重试次数；nil = 默认（2）。经 Nomi 网关时设 0：网关已经负责重连
	MaxRetries *int
	// Client：fetchImpl（网关按需启动时先等就绪）；nil = 全局 fetch
	Client *http.Client
}

// EnvProtocol：ENV_PROTOCOL
var EnvProtocol = map[string]string{"claude": "anthropic"}

func or(a, b string) string {
	if a != "" {
		return a
	}
	return b
}

// EnvProviderConfig：envProviderConfig
func EnvProviderConfig(e llm.LLMProviderEntry) Options {
	d, ok := llm.EnvEndpointDefaultsByID[e.ID]
	req := e.APIKey != ""
	if ok {
		req = d.RequiresAPIKey
	}
	return Options{
		ID:             e.ID,
		Protocol:       or(EnvProtocol[e.ID], "openai-chat"),
		APIKey:         e.APIKey,
		BaseURL:        or(e.BaseURL, or(d.BaseURL, "http://127.0.0.1")),
		DefaultModel:   or(e.Model, or(d.Model, "default")),
		RequiresAPIKey: &req,
		ExactUserAgent: hostports.NomiUserAgent(),
	}
}
