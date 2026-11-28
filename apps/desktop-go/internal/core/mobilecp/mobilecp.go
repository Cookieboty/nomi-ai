// Package mobilecp：手机控制面（可选的本机控制服务）。
//
// 手机是电脑旁的第二块屏与遥控器，不是独立的云端聊天界面：会话、工具调用、文件与 CLI 登录状态
// 都留在电脑上，电脑必须开着。默认关闭；只有用户在设置里打开「允许手机连接」
// （userData/settings.json 的 `mobileCp.allowPhone`）之后，控制端口才可能绑到局域网地址，
// 否则只听 127.0.0.1。手机连上后走一条受限的专用协议（mobilecp.v1，JSON 行 RPC，见 protocol.go），
// 不是契约 WebSocket（internal/contract/websocket.go 那道口子仍然只听回环、只认每窗口一次性 token，
// 手机拿不到完整契约：没有网关密钥、工作区写入、git、主题、CLI 登录）。
//
// 认证：先凭一次性配对密钥（设置里「配对新手机」生成的短时链接，5 分钟有效）拿到设备凭据，
// 之后每次连接只认设备 token。设备 token 明文只存 OS 钥匙串（go-keyring），
// userData/mobile-control/devices.json 里只有设备元信息（id、名称、创建/最后出现时间）。
// 不保存、也不转发任何 CLI 登录凭据或供应商 API Key。
package mobilecp

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/utils"
)

// SettingsFile：userData/mobile-control/settings.json 里开关的形状
type Settings struct {
	// AllowPhone：允许手机连接。false（默认）= 控制服务只听 127.0.0.1；与 startup.json 一样写入即生效，
	// 不需要重启（宿主订阅 settings.json 的变化重新绑定）。
	AllowPhone bool `json:"allowPhone"`
}

// SettingsStore：userData/settings.json 的一个分区（`mobileCp`），与其他设置共用同一个文件；
// 写回时原样保留别的键（mascot、桌面工具授权……），格式与 internal/core/settings 一致（缩进 + 结尾换行）。
type SettingsStore struct {
	path string
}

func NewSettingsStore(path string) *SettingsStore { return &SettingsStore{path: path} }

// Load：没有文件 / 没有这个分区 / 解析失败都按默认（关闭）处理。
// 只有字面量 true 才算打开——设置文件被写坏时宁可关着。
func (s *SettingsStore) Load() Settings {
	var out Settings
	raw, err := os.ReadFile(s.path)
	if err != nil {
		return out
	}
	top, ok := objectOf(raw)["mobileCp"].(map[string]any)
	if !ok {
		return out
	}
	out.AllowPhone, _ = top["allowPhone"].(bool)
	return out
}

// Save：改 mobileCp.allowPhone，保留文件里的其他键。
func (s *SettingsStore) Save(allowPhone bool) error {
	m := map[string]any{}
	if raw, err := os.ReadFile(s.path); err == nil {
		m = objectOf(raw)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	part, _ := m["mobileCp"].(map[string]any)
	next := map[string]any{}
	for k, v := range part {
		next[k] = v
	}
	next["allowPhone"] = allowPhone
	m["mobileCp"] = next
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		return err
	}
	return utils.WritePrivateFileAtomic(s.path, append(b, '\n'))
}

func objectOf(raw []byte) map[string]any {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		return map[string]any{}
	}
	return m
}
