package models

import (
	"regexp"
	"strings"
)

var nonChatModelParts = []string{
	"embed", "rerank", "tts", "whisper", "audio", "speech", "realtime",
	"moderation", "safeguard", "ocr", "lyria", "voxtral", "pixtral",
	"image", "dall-e", "flux", "video", "seedance", "seedream",
	"happyhorse", "kling", "sora", "wan2", "wanx", "hailuo", "vidu",
	"jimeng", "imagen", "cogvideo", "cogview", "midjourney", "ideogram",
	"recraft", "runway", "kolors", "kandinsky",
}

var nonChatTokenRe = regexp.MustCompile(`(?i)(?:^|[-_./])(?:veo|pika|luma|t2i|i2i|t2v|i2v)(?:$|[-_.\d])`)

// IsNonChatModel reports whether refOrID identifies a non-chat / non-coding model
// (image, video, audio, embedding, rerank, moderation, etc.).
func IsNonChatModel(refOrID string) bool {
	bare := refOrID
	if i := strings.LastIndexByte(refOrID, '/'); i >= 0 && i < len(refOrID)-1 {
		bare = refOrID[i+1:]
	}
	bare = strings.ToLower(strings.TrimSpace(bare))
	if bare == "" {
		return false
	}
	for _, part := range nonChatModelParts {
		if strings.Contains(bare, part) {
			return true
		}
	}
	return nonChatTokenRe.MatchString(bare)
}
