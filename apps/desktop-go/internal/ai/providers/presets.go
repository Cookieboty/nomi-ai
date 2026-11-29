package providers

import (
	_ "embed"
	"sync"

	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// presets_gen.json 是内置供应商预设 PROVIDER_PRESETS（含 GATEWAY_EXT 合并后的结果，键序即展示顺序）；
// 改预设直接改这个文件。
//
//go:embed presets_gen.json
var presetsJSON []byte

const (
	PresetsCheckedAt        = "2026-10-11"
	GatewayPresetsCheckedAt = "2026-10-21"
)

var (
	presetsOnce sync.Once
	presets     []*u.Obj
)

// ProviderPresets：PROVIDER_PRESETS（只读：调用方不要修改返回的对象）
func ProviderPresets() []*u.Obj {
	presetsOnce.Do(func() {
		v, err := u.Parse(presetsJSON)
		if err != nil {
			panic("providers: presets_gen.json: " + err.Error())
		}
		for _, p := range v.([]any) {
			presets = append(presets, p.(*u.Obj))
		}
	})
	return presets
}

// PresetCategoryLabels：PRESET_CATEGORY_LABELS
func PresetCategoryLabels() *u.Obj {
	return u.NewObj(
		"custom", "ai-runtime.providers.preset-custom",
		"vendor", "ai-runtime.providers.category-vendor",
		"platform", "ai-runtime.providers.category-platform",
	)
}

// FindPreset：findPreset(id)；id 为 nil（undefined）时没有匹配
func FindPreset(id any) *u.Obj {
	for _, p := range ProviderPresets() {
		if p.Get("id") == id {
			return p
		}
	}
	return nil
}
