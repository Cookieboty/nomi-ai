package shellhandlers

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/mobilecp"
)

// 手机控制面（docs/design/mobile-control-plane.md）设置页的六个过程：mobileCp.*。
//
// 注册时机：main.go 里 procs.Install 之后才构造 phoneCtl（它要等会话适配器），而 procs.Install 只给
// 「还没注册」的过程补桩，所以这里必须在 procs.Install 之前调用，用 getter 拿到稍后才填好的实例。
// 开关 / 配对 / 设备的变化由宿主接成 `mobileCp.changed`（见 mobilecp.Service.OnChanged），不在这里推。

// MobileCpState：设置页与事件用的状态；口令（配对链接、设备 token、指纹）一律不出现。
type MobileCpState = mobilecp.State

// MobileCpPairingLink：配对链接是一次性的口令，只在这一次的结果里出现。
// QRDataURL 是链接编码成的 PNG data URL（前端直接用 <img src> 显示，不请求网络）。
type MobileCpPairingLink struct {
	URL string `json:"url"`
	// ExpiresIn 有效期（秒）
	ExpiresIn int64  `json:"expiresIn"`
	QRDataURL string `json:"qrDataUrl,omitempty"`
}

// mobileCpError：内核自己的错误码原样交给视图（BAD_INPUT / FORBIDDEN / NOT_FOUND / UNAVAILABLE），
// 别的错误按 INTERNAL 回、原因写日志（配对链接不在这里出错消息里：错误里不带任何口令）。
func mobileCpError(err error) error {
	var pe *mobilecp.Error
	if errors.As(err, &pe) {
		return &contract.Error{Code: pe.Code, Message: pe.Message}
	}
	log.Printf("[mobilecp] %v", err)
	return &contract.Error{Code: "INTERNAL", Message: "mobile control plane failed"}
}

// mobileCpQRSide：二维码图片边长（像素，含静区）。链接约 150 字节，版本 8 上下，
// 8 像素 / 模块够手机在设置页的缩略尺寸下扫出来。
const mobileCpQRSide = 8

// InstallMobileCp：挂 mobileCp.*（设置 → 隐私与权限 → 手机）。
// svc 是懒取：main.go 在 procs.Install 之后才建服务，返回 nil 时过程回 UNAVAILABLE。
func InstallMobileCp(r *contract.Router, svc func() *mobilecp.Service) {
	need := func() (*mobilecp.Service, error) {
		if s := svc(); s != nil {
			return s, nil
		}
		return nil, unavailable("mobileCp")
	}
	r.Call("mobileCp.state", func(context.Context, contract.Caller, json.RawMessage) (any, error) {
		s, err := need()
		if err != nil {
			return nil, err
		}
		return s.State(), nil
	})
	r.Call("mobileCp.setAllowPhone", func(_ context.Context, _ contract.Caller, raw json.RawMessage) (any, error) {
		var in struct {
			Allow *bool `json:"allow"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, badInput(err)
		}
		if in.Allow == nil {
			return nil, &contract.Error{Code: "BAD_INPUT", Message: "allow is required"}
		}
		s, err := need()
		if err != nil {
			return nil, err
		}
		if err := s.SetAllowPhone(*in.Allow); err != nil {
			return nil, mobileCpError(err)
		}
		return s.State(), nil
	})
	// 配对链接对外公布的地址（用户自己搭的 Tailscale / Headscale / WireGuard / Cloudflare Tunnel / frp）：
	// 空字符串 = 自动用本机局域网 IPv4。只收一个主机名或 IP（不带协议 / 端口 / 路径 / 通配符），
	// 内核再校验一次；它同时进 Host 白名单（只认这一个名字）与证书 SAN。认证模型不变。
	r.Call("mobileCp.setAdvertisedHost", func(_ context.Context, _ contract.Caller, raw json.RawMessage) (any, error) {
		var in struct {
			Host *string `json:"host"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, badInput(err)
		}
		if in.Host == nil {
			return nil, &contract.Error{Code: "BAD_INPUT", Message: "host is required"}
		}
		s, err := need()
		if err != nil {
			return nil, err
		}
		if err := s.SetAdvertisedHost(*in.Host); err != nil {
			return nil, mobileCpError(err)
		}
		return s.State(), nil
	})
	// 「在局域网里被发现」（mDNS，docs/design/mobile-control-plane.md）：只决定「允许手机连接」开着时
	// 要不要广告 `_nomimobilecp._tcp`，关掉立刻撤回。它不是凭据：认证模型不变，新手机仍然要配对链接。
	r.Call("mobileCp.setDiscoverable", func(_ context.Context, _ contract.Caller, raw json.RawMessage) (any, error) {
		var in struct {
			On *bool `json:"on"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, badInput(err)
		}
		if in.On == nil {
			return nil, &contract.Error{Code: "BAD_INPUT", Message: "on is required"}
		}
		s, err := need()
		if err != nil {
			return nil, err
		}
		if err := s.SetDiscoverable(*in.On); err != nil {
			return nil, mobileCpError(err)
		}
		return s.State(), nil
	})
	// 可选的自托管中继（docs/features/mobile-control-reachability.md）：默认关；打开必须给合法的 wss:// 地址。
	// 中继只转发端到端加密的密文、不是真相源；运营方访问口令只进系统钥匙串（accessSecret 不传 = 不改）。
	r.Call("mobileCp.setRelay", func(_ context.Context, _ contract.Caller, raw json.RawMessage) (any, error) {
		var in struct {
			Enabled      *bool   `json:"enabled"`
			URL          *string `json:"url"`
			AccessSecret *string `json:"accessSecret"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, badInput(err)
		}
		if in.Enabled == nil || in.URL == nil {
			return nil, &contract.Error{Code: "BAD_INPUT", Message: "enabled and url are required"}
		}
		s, err := need()
		if err != nil {
			return nil, err
		}
		if err := s.SetRelay(*in.Enabled, *in.URL, in.AccessSecret); err != nil {
			switch {
			case errors.Is(err, mobilecp.ErrRelayURL), errors.Is(err, mobilecp.ErrRelayNeedsURL),
				errors.Is(err, mobilecp.ErrRelayAccessSecret):
				return nil, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
			}
			return nil, mobileCpError(err)
		}
		return s.State(), nil
	})
	// 可选的推送提醒：只发到用户自己的 ntfy 主题（https://主机/主题），正文是固定提示、不带会话内容；
	// 访问令牌只进系统钥匙串（token 不传 = 不改）。
	r.Call("mobileCp.setPush", func(_ context.Context, _ contract.Caller, raw json.RawMessage) (any, error) {
		var in struct {
			Enabled *bool   `json:"enabled"`
			URL     *string `json:"url"`
			Token   *string `json:"token"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, badInput(err)
		}
		if in.Enabled == nil || in.URL == nil {
			return nil, &contract.Error{Code: "BAD_INPUT", Message: "enabled and url are required"}
		}
		s, err := need()
		if err != nil {
			return nil, err
		}
		if err := s.SetPush(*in.Enabled, *in.URL, in.Token); err != nil {
			switch {
			case errors.Is(err, mobilecp.ErrPushURL), errors.Is(err, mobilecp.ErrPushNeedsURL),
				errors.Is(err, mobilecp.ErrPushToken):
				return nil, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
			}
			return nil, mobileCpError(err)
		}
		return s.State(), nil
	})
	// 测试推送：同步发一条固定正文的提醒；失败报类别（不含对端文本）
	r.Call("mobileCp.testPush", func(ctx context.Context, _ contract.Caller, _ json.RawMessage) (any, error) {
		s, err := need()
		if err != nil {
			return nil, err
		}
		if err := s.TestPush(ctx); err != nil {
			if errors.Is(err, mobilecp.ErrPushOff) {
				return nil, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
			}
			return nil, mobileCpError(err)
		}
		return s.State(), nil
	})
	r.Call("mobileCp.pairingLink", func(context.Context, contract.Caller, json.RawMessage) (any, error) {
		s, err := need()
		if err != nil {
			return nil, err
		}
		url, _, ttl, err := s.PairingLink()
		if err != nil {
			return nil, mobileCpError(err)
		}
		out := MobileCpPairingLink{URL: url, ExpiresIn: int64(ttl / time.Second)}
		// url 是口令：只编码进二维码的像素里，不写日志
		if png, err := mobilecp.QRPNG(url, mobileCpQRSide); err != nil {
			log.Printf("[mobilecp] qr encode failed: %v", err) // 只记原因，不记链接
		} else {
			out.QRDataURL = "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
		}
		return out, nil
	})
	r.Call("mobileCp.cancelPairing", func(context.Context, contract.Caller, json.RawMessage) (any, error) {
		s, err := need()
		if err != nil {
			return nil, err
		}
		s.CancelPairing()
		return s.State(), nil
	})
	r.Call("mobileCp.revokeDevice", func(_ context.Context, _ contract.Caller, raw json.RawMessage) (any, error) {
		var in struct {
			ID string `json:"id"`
		}
		if err := json.Unmarshal(raw, &in); err != nil {
			return nil, badInput(err)
		}
		if in.ID == "" || len(in.ID) > 64 {
			return nil, &contract.Error{Code: "BAD_INPUT", Message: "id is required"}
		}
		s, err := need()
		if err != nil {
			return nil, err
		}
		if err := s.RevokeDevice(in.ID); err != nil {
			return nil, mobileCpError(err)
		}
		return s.State(), nil
	})
}
