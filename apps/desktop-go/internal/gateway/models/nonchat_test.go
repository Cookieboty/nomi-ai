package models

import "testing"

func TestIsNonChatModel(t *testing.T) {
	nonChatCases := []string{
		"happyhorse-1.0",
		"provider/happyhorse-1.0",
		"vendor/media/HappyHorse-1.5",
		"seedance-1-0",
		"seedream-3.0",
		"kling-v2",
		"sora-2",
		"veo-3.0",
		"pika-2",
		"luma-ray-2",
		"wan2.2-t2i-flash",
		"dall-e-3",
		"text-embedding-3-large",
		"tts-1",
		"whisper-1",
		"gpt-image-1",
		"bge-reranker-v2",
		"omni-moderation-latest",
		"hailuo-02",
		"jimeng-3.0",
	}
	for _, id := range nonChatCases {
		if !IsNonChatModel(id) {
			t.Errorf("IsNonChatModel(%q) = false, want true", id)
		}
	}

	chatCases := []string{
		"kimi-k2.5",
		"provider/kimi-k2.5",
		"qwen3-coder-plus",
		"claude-sonnet-4-6",
		"gpt-5.5",
		"gemini-2.5-pro",
		"deepseek-chat",
		"glm-4.7",
		"minimax-m2",
		"grok-4.6",
		"video-proxy/claude-sonnet-4-6",
	}
	for _, id := range chatCases {
		if IsNonChatModel(id) {
			t.Errorf("IsNonChatModel(%q) = true, want false", id)
		}
	}
}
