package shellhandlers

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"log"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/mobilecp"
)

// 手机控制面（docs/design/mobile-control-plane.md）设置页的过程：mobileCp.*。
//
// 注册时机：bootstrap.initHandlers 里 procs.Install 之后才构造 phoneCtl（它要等会话适配器），而 procs.Install 只给
// 「还没注册」的过程补桩，所以这里必须在 procs.Install 之前调用，用 getter 拿到稍后才填好的实例。
// 开关 / 配对 / 设备的变化由宿主接成 `mobileCp.changed`（见 mobilecp.Service.OnChanged），不在这里推。

// MobileCpState：设置页与事件用的状态；口令（配对链接、设备 token、指纹）一律不出现。
type MobileCpState = mobilecp.State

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

func mobileCpState[T any](s *mobilecp.Service) (T, error) {
	return contract.Transcode[T](s.State())
}

// requiredJSONKey：字段出现且不是 null（用来区分「没传 / null」和合法的零值，例如 allow=false、host=""）。
func requiredJSONKey(raw json.RawMessage, key string) bool {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m); err != nil {
		return false
	}
	v, ok := m[key]
	if !ok {
		return false
	}
	t := bytes.TrimSpace(v)
	return len(t) > 0 && string(t) != "null"
}

// mobileCpQRSide：二维码图片边长（像素，含静区）。链接约 150 字节，版本 8 上下，
// 8 像素 / 模块够手机在设置页的缩略尺寸下扫出来。
const mobileCpQRSide = 8

// InstallMobileCp：挂 mobileCp.*（设置 → 隐私与权限 → 手机）。
// svc 是懒取：bootstrap 在 procs.Install 之后才建服务，返回 nil 时过程回 UNAVAILABLE。
func InstallMobileCp(r *contract.Router, svc func() *mobilecp.Service) {
	need := func() (*mobilecp.Service, error) {
		if s := svc(); s != nil {
			return s, nil
		}
		return nil, unavailable("mobileCp")
	}
	contract.CallTyped(r, gen.ProcMobileCpState, func(context.Context, contract.Caller, gen.MobileCpStateInputT) (gen.MobileCpStateOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.MobileCpStateOutputT{}, err
		}
		return mobileCpState[gen.MobileCpStateOutputT](s)
	})
	contract.CallTypedWithRaw(r, gen.ProcMobileCpSetAllowPhone, func(_ context.Context, _ contract.Caller, in gen.MobileCpSetAllowPhoneInputT, raw json.RawMessage) (gen.MobileCpSetAllowPhoneOutputT, error) {
		if !requiredJSONKey(raw, "allow") {
			return gen.MobileCpSetAllowPhoneOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "allow is required"}
		}
		s, err := need()
		if err != nil {
			return gen.MobileCpSetAllowPhoneOutputT{}, err
		}
		if err := s.SetAllowPhone(in.Allow); err != nil {
			return gen.MobileCpSetAllowPhoneOutputT{}, mobileCpError(err)
		}
		return mobileCpState[gen.MobileCpSetAllowPhoneOutputT](s)
	})
	// 配对链接对外公布的地址（用户自己搭的 Tailscale / Headscale / WireGuard / Cloudflare Tunnel / frp）：
	// 空字符串 = 自动用本机局域网 IPv4。只收一个主机名或 IP（不带协议 / 端口 / 路径 / 通配符），
	// 内核再校验一次；它同时进 Host 白名单（只认这一个名字）与证书 SAN。认证模型不变。
	contract.CallTypedWithRaw(r, gen.ProcMobileCpSetAdvertisedHost, func(_ context.Context, _ contract.Caller, in gen.MobileCpSetAdvertisedHostInputT, raw json.RawMessage) (gen.MobileCpSetAdvertisedHostOutputT, error) {
		if !requiredJSONKey(raw, "host") {
			return gen.MobileCpSetAdvertisedHostOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "host is required"}
		}
		s, err := need()
		if err != nil {
			return gen.MobileCpSetAdvertisedHostOutputT{}, err
		}
		if err := s.SetAdvertisedHost(in.Host); err != nil {
			return gen.MobileCpSetAdvertisedHostOutputT{}, mobileCpError(err)
		}
		return mobileCpState[gen.MobileCpSetAdvertisedHostOutputT](s)
	})
	// 「在局域网里被发现」（mDNS，docs/design/mobile-control-plane.md）：只决定「允许手机连接」开着时
	// 要不要广告 `_nomimobilecp._tcp`，关掉立刻撤回。它不是凭据：认证模型不变，新手机仍然要配对链接。
	contract.CallTypedWithRaw(r, gen.ProcMobileCpSetDiscoverable, func(_ context.Context, _ contract.Caller, in gen.MobileCpSetDiscoverableInputT, raw json.RawMessage) (gen.MobileCpSetDiscoverableOutputT, error) {
		if !requiredJSONKey(raw, "on") {
			return gen.MobileCpSetDiscoverableOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "on is required"}
		}
		s, err := need()
		if err != nil {
			return gen.MobileCpSetDiscoverableOutputT{}, err
		}
		if err := s.SetDiscoverable(in.On); err != nil {
			return gen.MobileCpSetDiscoverableOutputT{}, mobileCpError(err)
		}
		return mobileCpState[gen.MobileCpSetDiscoverableOutputT](s)
	})
	// 可选的自托管中继（docs/features/mobile-control-reachability.md）：默认关；打开必须给合法的 wss:// 地址。
	// 中继只转发端到端加密的密文、不是真相源；运营方访问口令只进系统钥匙串（accessSecret 不传 = 不改）。
	contract.CallTypedWithRaw(r, gen.ProcMobileCpSetRelay, func(_ context.Context, _ contract.Caller, in gen.MobileCpSetRelayInputT, raw json.RawMessage) (gen.MobileCpSetRelayOutputT, error) {
		if !requiredJSONKey(raw, "enabled") || !requiredJSONKey(raw, "url") {
			return gen.MobileCpSetRelayOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "enabled and url are required"}
		}
		s, err := need()
		if err != nil {
			return gen.MobileCpSetRelayOutputT{}, err
		}
		if err := s.SetRelay(in.Enabled, in.Url, in.AccessSecret); err != nil {
			switch {
			case errors.Is(err, mobilecp.ErrRelayURL), errors.Is(err, mobilecp.ErrRelayNeedsURL),
				errors.Is(err, mobilecp.ErrRelayAccessSecret):
				return gen.MobileCpSetRelayOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
			}
			return gen.MobileCpSetRelayOutputT{}, mobileCpError(err)
		}
		return mobileCpState[gen.MobileCpSetRelayOutputT](s)
	})
	// 可选的推送提醒：只发到用户自己的 ntfy 主题（https://主机/主题），正文是固定提示、不带会话内容；
	// 访问令牌只进系统钥匙串（token 不传 = 不改）。
	contract.CallTypedWithRaw(r, gen.ProcMobileCpSetPush, func(_ context.Context, _ contract.Caller, in gen.MobileCpSetPushInputT, raw json.RawMessage) (gen.MobileCpSetPushOutputT, error) {
		if !requiredJSONKey(raw, "enabled") || !requiredJSONKey(raw, "url") {
			return gen.MobileCpSetPushOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "enabled and url are required"}
		}
		s, err := need()
		if err != nil {
			return gen.MobileCpSetPushOutputT{}, err
		}
		if err := s.SetPush(in.Enabled, in.Url, in.Token); err != nil {
			switch {
			case errors.Is(err, mobilecp.ErrPushURL), errors.Is(err, mobilecp.ErrPushNeedsURL),
				errors.Is(err, mobilecp.ErrPushToken):
				return gen.MobileCpSetPushOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
			}
			return gen.MobileCpSetPushOutputT{}, mobileCpError(err)
		}
		return mobileCpState[gen.MobileCpSetPushOutputT](s)
	})
	// 测试推送：同步发一条固定正文的提醒；失败报类别（不含对端文本）
	contract.CallTyped(r, gen.ProcMobileCpTestPush, func(ctx context.Context, _ contract.Caller, _ gen.MobileCpTestPushInputT) (gen.MobileCpTestPushOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.MobileCpTestPushOutputT{}, err
		}
		if err := s.TestPush(ctx); err != nil {
			if errors.Is(err, mobilecp.ErrPushOff) {
				return gen.MobileCpTestPushOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
			}
			return gen.MobileCpTestPushOutputT{}, mobileCpError(err)
		}
		return mobileCpState[gen.MobileCpTestPushOutputT](s)
	})
	contract.CallTyped(r, gen.ProcMobileCpPairingLink, func(context.Context, contract.Caller, gen.MobileCpPairingLinkInputT) (gen.MobileCpPairingLinkOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.MobileCpPairingLinkOutputT{}, err
		}
		url, _, ttl, err := s.PairingLink()
		if err != nil {
			return gen.MobileCpPairingLinkOutputT{}, mobileCpError(err)
		}
		out := gen.MobileCpPairingLinkOutputT{Url: url, ExpiresIn: float64(ttl / time.Second)}
		// url 是口令：只编码进二维码的像素里，不写日志
		if png, err := mobilecp.QRPNG(url, mobileCpQRSide); err != nil {
			log.Printf("[mobilecp] qr encode failed: %v", err) // 只记原因，不记链接
		} else {
			qr := "data:image/png;base64," + base64.StdEncoding.EncodeToString(png)
			out.QrDataUrl = &qr
		}
		return out, nil
	})
	contract.CallTyped(r, gen.ProcMobileCpCancelPairing, func(context.Context, contract.Caller, gen.MobileCpCancelPairingInputT) (gen.MobileCpCancelPairingOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.MobileCpCancelPairingOutputT{}, err
		}
		s.CancelPairing()
		return mobileCpState[gen.MobileCpCancelPairingOutputT](s)
	})
	// 短码：明文只在这一次结果里返回（已格式化），不写日志。短码本身不能授权。
	contract.CallTyped(r, gen.ProcMobileCpShortCode, func(context.Context, contract.Caller, gen.MobileCpShortCodeInputT) (gen.MobileCpShortCodeOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.MobileCpShortCodeOutputT{}, err
		}
		code, ttl, err := s.ShortCode()
		if err != nil {
			return gen.MobileCpShortCodeOutputT{}, mobileCpError(err)
		}
		return gen.MobileCpShortCodeOutputT{Code: mobilecp.FormatShortCode(code), ExpiresIn: float64(ttl / time.Second)}, nil
	})
	contract.CallTyped(r, gen.ProcMobileCpCancelShortCode, func(context.Context, contract.Caller, gen.MobileCpCancelShortCodeInputT) (gen.MobileCpCancelShortCodeOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.MobileCpCancelShortCodeOutputT{}, err
		}
		s.CancelShortCode()
		return mobileCpState[gen.MobileCpCancelShortCodeOutputT](s)
	})
	contract.CallTyped(r, gen.ProcMobileCpConfirmPair, func(_ context.Context, _ contract.Caller, in gen.MobileCpConfirmPairInputT) (gen.MobileCpConfirmPairOutputT, error) {
		if in.Id == "" || len(in.Id) > 64 {
			return gen.MobileCpConfirmPairOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "id is required"}
		}
		s, err := need()
		if err != nil {
			return gen.MobileCpConfirmPairOutputT{}, err
		}
		if err := s.ConfirmPair(in.Id); err != nil {
			return gen.MobileCpConfirmPairOutputT{}, mobileCpError(err)
		}
		return mobileCpState[gen.MobileCpConfirmPairOutputT](s)
	})
	contract.CallTyped(r, gen.ProcMobileCpRejectPair, func(_ context.Context, _ contract.Caller, in gen.MobileCpRejectPairInputT) (gen.MobileCpRejectPairOutputT, error) {
		if in.Id == "" || len(in.Id) > 64 {
			return gen.MobileCpRejectPairOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "id is required"}
		}
		s, err := need()
		if err != nil {
			return gen.MobileCpRejectPairOutputT{}, err
		}
		if err := s.RejectPair(in.Id); err != nil {
			return gen.MobileCpRejectPairOutputT{}, mobileCpError(err)
		}
		return mobileCpState[gen.MobileCpRejectPairOutputT](s)
	})
	contract.CallTyped(r, gen.ProcMobileCpRevokeDevice, func(_ context.Context, _ contract.Caller, in gen.MobileCpRevokeDeviceInputT) (gen.MobileCpRevokeDeviceOutputT, error) {
		if in.Id == "" || len(in.Id) > 64 {
			return gen.MobileCpRevokeDeviceOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "id is required"}
		}
		s, err := need()
		if err != nil {
			return gen.MobileCpRevokeDeviceOutputT{}, err
		}
		if err := s.RevokeDevice(in.Id); err != nil {
			return gen.MobileCpRevokeDeviceOutputT{}, mobileCpError(err)
		}
		return mobileCpState[gen.MobileCpRevokeDeviceOutputT](s)
	})
}
