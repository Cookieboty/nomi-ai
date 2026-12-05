package mobilecp

// 手机控制面协议 mobilecp.v1：WebSocket 上的 JSON 行 RPC，与桌面契约（nomi.contract.v1）完全分开。
//
// 一帧 = 一条 JSON：
//   请求  {"id":"1","method":"hello","params":{…}}
//   响应  {"id":"1","result":{…}} 或 {"id":"1","error":{"code":"UNAUTHORIZED","message":"…"}}
// 并在 JSON 之外带 `v: 1`（协议版本）。手机不认桌面契约，桌面契约的 Router 也不会把任何过程
// 直接转发到手机上：这里只暴露下面 methods 表里的方法，其余一律 NOT_FOUND。
//
// 切片 1 固定了配对 / 设备 / 握手的形状；切片 2 把会话类方法接到电脑上已有的真相源
// （convstore / 标签转录 / 运行时过程，经宿主注入的 SessionSource，见 sessions.go），不另建会话存储。
// 宿主没接真相源（或没有这个能力）时会话类方法回 UNAVAILABLE。
//
// 撤销范围：设备 token 只能撤销它自己（devices.revoke 的 id 必须等于这条连接认证到的设备）。
// 撤销别的设备一律 FORBIDDEN（不是 NOT_FOUND：不透露对方是否存在）。电脑是唯一能撤销任意设备的一方
// （设置 → 隐私与权限 → 手机，契约 mobileCp.revokeDevice → Service.RevokeDevice）。
// devices.list 仍列出全部已配对的手机（只有名字与时间，没有 token），手机据此能看到谁配过对。

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Protocol：WebSocket 子协议名（握手时必须带上，用来挡掉浏览器里简单的跨站连接）
const Protocol = "mobilecp.v1"

// ProtocolVersion：hello 回报，也是每帧的 v
const ProtocolVersion = 1

// maxFrameBytes：一帧的大小上限（会话历史之后走分页，不靠一帧塞完）
const maxFrameBytes = 256 << 10

// 错误码（切片 2 的会话方法沿用同一套）
const (
	CodeBadInput     = "BAD_INPUT"
	CodeUnauthorized = "UNAUTHORIZED"
	CodeForbidden    = "FORBIDDEN"
	CodeNotFound     = "NOT_FOUND"
	CodeUnavailable  = "UNAVAILABLE"
	CodeInternal     = "INTERNAL"
)

// Error：协议错误
type Error struct {
	Code, Message string
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

func errCode(code, msg string) error { return &Error{Code: code, Message: msg} }

// NewError：真相源（宿主的会话适配器）用门面已有的码直接报错（mapSourceErr 原样保留）。
// 只接受上面这几种码；别的（契约 / 运行时内部的码）不要在手机协议上出现。
func NewError(code, msg string) error {
	switch code {
	case CodeBadInput, CodeUnauthorized, CodeForbidden, CodeNotFound, CodeUnavailable, CodeInternal:
		return errCode(code, msg)
	}
	return errCode(CodeInternal, msg)
}

// request / response 帧
type clientFrame struct {
	V      int             `json:"v,omitempty"`
	ID     string          `json:"id"`
	Method string          `json:"method"`
	Params json.RawMessage `json:"params,omitempty"`
}

type errorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

type serverFrame struct {
	V      int           `json:"v"`
	ID     string        `json:"id,omitempty"`
	Result any           `json:"result,omitempty"`
	Error  *errorPayload `json:"error,omitempty"`
	Event  string        `json:"event,omitempty"`
	Data   any           `json:"data,omitempty"`
}

// Hello：hello 的返回：电脑自报身份、协议版本与手机能用哪些方法。
// Reachability 是这条连接走的路："lan"（同一局域网）/ "tunnel"（用户自己搭的通道：这次用 Host 头
// 连的就是设置里填的「对外公布的地址」，非局域网、非回环）/ "loopback"（只在本机）。
// 三种路径的认证、协议与 TLS 固定完全一样：它只是告诉手机「现在是怎么找到电脑的」，不是认证级别，
// 也不是新的认证模型。电脑必须一直开着、在线（见 docs/features/mobile-control-reachability.md）。
type Hello struct {
	Protocol     int    `json:"protocol"`
	Server       string `json:"server"` // 应用名（hostports.GoProductName）
	DeviceID     string `json:"deviceId"`
	DeviceName   string `json:"deviceName"`
	Hostname     string `json:"hostname"`
	Reachability string `json:"reachability"`
	// TLS：控制服务证书公钥的固定值（与配对链接里的 tls 相同），手机 App 每次连上都核对
	TLS TLSInfo `json:"tls"`
	// AdvertisedHost / Port：自己在设置里填的「对外公布的地址」与当前控制服务端口（见 host.go）。
	// 已配对手机在已鉴权的连接上（直连或经中继）记下它们，离开局域网后按「保存地址 → mDNS →
	// 这个地址 → 用户自己的中继」重连。空 = 没填（手机那边要丢掉之前记下的通道地址）；
	// 只有已认证的连接才调得到 hello（见 conn.loop），地址本身只是主机名 / IP，不是凭据。
	// 电脑后来改了这个地址时，还会用 hello.advertised 事件推给已经在线的手机（直连或经中继）。
	AdvertisedHost string         `json:"advertisedHost,omitempty"`
	Port           int            `json:"port,omitempty"`
	Methods        map[string]any `json:"methods"` // method → {"status":"ready"} | {"status":"planned"}
	Capabilities   []string       `json:"capabilities"`
}

// EventAdvertised：电脑改了「对外公布的地址」时，推给所有已认证的在线手机（直连或经中继）。
// data 与 hello 的 advertisedHost / port 相同（清空时两者都省略）；type 与事件名一致。
const EventAdvertised = "hello.advertised"

// Status：方法状态
const (
	StatusReady   = "ready"
	StatusPlanned = "planned"
)

// methods：手机能调的全部方法（白名单）。Note 是这一版接的电脑侧真相源（只用它的窄门面，不转发过程）。
var methods = []struct {
	Name   string
	Status string
	Note   string
}{
	{"hello", StatusReady, ""},
	{"pair.complete", StatusReady, "配对链接（一次性、5 分钟）换设备凭据"},
	{"pair.offer", StatusReady, "短码请求配对；电脑确认后才签发凭据"},
	{"devices.list", StatusReady, ""},
	{"devices.revoke", StatusReady, "只能撤销自己；其他设备在电脑上撤销"},
	{"sessions.list", StatusReady, "convstore 索引 + 运行时状态 / harness 标签"},
	{"sessions.history", StatusReady, "conversations.messages / harness.tabMessages"},
	{"sessions.subscribe", StatusReady, "运行时变化 + harness 标签事件（适配器推给门面）"},
	{"sessions.send", StatusReady, "conversations.runtimeSend / harness.tabSend"},
	{"sessions.cancel", StatusReady, "conversations.runtimeCancel / harness.tabCancel"},
	{"sessions.approve", StatusReady, "conversations.runtimeApprove / harness.replyPermission"},
	{"sessions.reject", StatusReady, "conversations.runtimeApprove / harness.replyPermission"},
	{"sessions.answerQuestion", StatusReady, "askuser.AnswerDispatched（结构化提问卡片作答/跳过）"},
	{"sessions.runtimes", StatusReady, "当前会话或新建会话可用的底座与已授权项目"},
	{"sessions.switchRuntime", StatusReady, "切换会话底座"},
	{"sessions.setProject", StatusReady, "绑定或切换会话工作目录（projects.Store）"},
	{"sessions.create", StatusReady, "新建会话"},
	{"sessions.changes", StatusReady, "会话工作区变更文件树与 Diff 预览"},
	{"sessions.modelCatalog", StatusReady, "读取会话可用模型、思考深度档位、来源与账号列表"},
	{"sessions.setModel", StatusReady, "切换会话或全局模型、思考深度、来源或账号"},
	{"workspace.dirs", StatusReady, "安全浏览电脑端工作区目录（经 CheckProtectedDir 守卫）"},
	{"workspace.pickDir", StatusReady, "选中电脑端文件夹并注册为已授权项目"},
	{"sessions.image.start", StatusReady, "会话多模态发图：开始上传图片"},
	{"sessions.image.chunk", StatusReady, "会话多模态发图：上传图片分块"},
	{"sessions.image.finish", StatusReady, "会话多模态发图：校验并导入聊天素材库"},
	{"sessions.image.get", StatusReady, "分块读取会话内的 chat-asset 图片"},
	{"quota.list", StatusReady, "读取 Antigravity / Claude / Codex / Grok 订阅额度缓存"},
	{"quota.refresh", StatusReady, "按需刷新单个或全部订阅底座的实时额度"},
	{"relay.info", StatusReady, "可选自托管中继的地址（手机在局域网 / 自建通道上连着时记下，离开后经中继连回来）"},
	{"push.get", StatusReady, "读取后台 ntfy 推送设置与状态（不含令牌）"},
	{"push.set", StatusReady, "手机端配置后台 ntfy 推送（令牌存电脑系统钥匙串）"},
	{"push.test", StatusReady, "触发一条测试后台推送"},
	{"files.info", StatusReady, "落盘位置与单文件上限（25 MiB）"},
	{"files.put.start", StatusReady, "手机发到电脑：开始（未完成前写在临时文件）"},
	{"files.put.chunk", StatusReady, "手机发到电脑：按序写入一块"},
	{"files.put.finish", StatusReady, "手机发到电脑：校验并落到「From Phone」"},
	{"files.put.cancel", StatusReady, "取消一次未完成的发送"},
	{"files.list", StatusReady, "列出电脑「To Phone」里可接收的文件"},
	{"files.get.chunk", StatusReady, "从电脑接收：按偏移读一块"},
}

func methodPlan() map[string]any {
	out := make(map[string]any, len(methods))
	for _, m := range methods {
		out[m.Name] = map[string]any{"status": m.Status}
	}
	return out
}

// unknownMethod：白名单之外（包括桌面契约的过程名）一律 NOT_FOUND。
func (s *Service) unknownMethod(name string) (any, error) {
	return nil, errCode(CodeNotFound, "method "+name+" not found")
}

// ---- 各方法的入参与结果 ----

type pairOfferParams struct {
	Code string `json:"code"`
	Name string `json:"name"`
}

type pairCompleteParams struct {
	Secret string `json:"secret"`
	// Name：手机自己报的机型 / 名字，只当显示用（cleanName）
	Name string `json:"name"`
}

// PairResult：配对成功 = 设备凭据。token 这里之后不再回显给任何桌面界面。
type PairResult struct {
	Device   Device `json:"device"`
	Token    string `json:"token"`
	Protocol int    `json:"protocol"`
	// Relay：可选中继的凭据（手机与 token 一起存）。零值（两字段都空）= 这次没生成 relayKey
	// （钥匙串写不进去），这台设备只能直连，重新配对再拿。
	Relay RelayCredential `json:"relay"`
}

type devicesRevokeParams struct {
	ID string `json:"id"`
}

// revokeResult：devices.revoke 的结果。Self 只在服务端内部用（它决定这次响应之后要不要断开连接），
// 不是协议字段：设备的 self 看 hello.deviceId 与 devices.list 里的 id，conn.loop 发帧时只发 Revoked。
type revokeResult struct {
	Revoked bool `json:"revoked"`
	Self    bool `json:"-"`
}

var errNotAuthed = errCode(CodeUnauthorized, "device token required")

// relayAuthMethod：中继上的逻辑连接先用它换设备 token（见 conn.go / relay.go）。每条连接只能用一次。
const relayAuthMethod = "relay.auth"

// errNoPairOverRelay：中继上不做配对（新手机要先经局域网配对链接或短码）
var errNoPairOverRelay = errCode(CodeForbidden, "pairing is not available over the relay")

// isPairingMethod：未认证连接上允许的方法（成功后仍不自动授权短码，短码要等电脑确认）。
func isPairingMethod(m string) bool {
	return m == "pair.complete" || m == "pair.offer"
}

type relayAuthParams struct {
	Token string `json:"token"`
}

// handleRelayAuth：中继上的 token 认证。token 必须对得上，而且就是这条中继 worker 那台设备的
// （别的已配对手机的 token 在这个邮箱上不算数）。
func (s *Service) handleRelayAuth(c *conn, params json.RawMessage) error {
	var in relayAuthParams
	if len(params) == 0 || json.Unmarshal(params, &in) != nil || in.Token == "" {
		return errNotAuthed
	}
	dev, ok := s.devices.authenticate(in.Token)
	if !ok || dev == nil || c.relayDevID == "" || dev.ID != c.relayDevID {
		return errNotAuthed
	}
	// 写入前再确认一次开关、停止状态与设备未被撤销
	s.mu.Lock()
	active := s.enabled && !s.stopped && s.devices.exists(dev.ID)
	s.mu.Unlock()
	if !active {
		return errNotAuthed
	}
	c.setDevice(dev)
	s.changed()
	return nil
}

// dispatch：认证后按白名单分发（ctx 随连接关闭取消；c 是这条连接，订阅事件推给它）
func (s *Service) dispatch(ctx context.Context, c *conn, method string, params json.RawMessage) (any, error) {
	dev := c.device()
	switch method {
	case "hello":
		return s.hello(*dev, c.reason), nil
	case "devices.list":
		return map[string]any{"devices": s.devices.list()}, nil
	case "devices.revoke":
		var in devicesRevokeParams
		if len(params) == 0 || json.Unmarshal(params, &in) != nil || in.ID == "" {
			return nil, errCode(CodeBadInput, "id is required")
		}
		// 设备凭据只能撤销它自己（见本文件顶部的撤销范围）。别的设备一律 FORBIDDEN：
		// 先判权限再看是否存在，不向调用者透露「这个 id 有没有配对」。
		if in.ID != dev.ID {
			return nil, errCode(CodeForbidden, "a device can only revoke itself")
		}
		ok, err := s.devices.revoke(in.ID)
		if err != nil {
			return nil, errCode(CodeInternal, "revoke failed")
		}
		if !ok {
			return nil, errCode(CodeNotFound, "unknown device")
		}
		// self 只是给 conn.loop 的：手机撤掉的是自己时，连接在这次响应之后结束（see conn.loop）。
		// 它不是协议字段，conn.loop 发出去之前会去掉（revokeResult）。
		return revokeResult{Revoked: true, Self: in.ID == dev.ID}, nil
	case "sessions.list":
		return s.doList(ctx)
	case "sessions.history":
		return s.doHistory(ctx, params)
	case "sessions.subscribe":
		return s.doSubscribe(ctx, c, params)
	case "sessions.send":
		return s.doSend(ctx, params)
	case "sessions.cancel":
		return s.doCancel(ctx, params)
	case "sessions.approve":
		return s.doApproval(ctx, params, true)
	case "sessions.reject":
		return s.doApproval(ctx, params, false)
	case "sessions.answerQuestion":
		return s.doAnswerQuestion(ctx, params)
	case "sessions.runtimes":
		return s.doRuntimes(ctx, params)
	case "sessions.switchRuntime":
		return s.doSwitchRuntime(ctx, params)
	case "sessions.setProject":
		return s.doSetSessionProject(ctx, params)
	case "sessions.create":
		return s.doCreateSession(ctx, params)
	case "sessions.changes":
		return s.doChanges(ctx, params)
	case "sessions.modelCatalog":
		return s.doModelCatalog(ctx, params)
	case "sessions.setModel":
		return s.doSetModel(ctx, params)
	case "workspace.dirs":
		return s.doWorkspaceDirs(ctx, params)
	case "workspace.pickDir":
		return s.doWorkspacePickDir(ctx, params)
	case "sessions.image.start":
		return s.doImageStart(ctx, c, params)
	case "sessions.image.chunk":
		return s.doImageChunk(c, params)
	case "sessions.image.finish":
		return s.doImageFinish(ctx, c, params)
	case "sessions.image.get":
		return s.doImageGet(ctx, params)
	case "quota.list":
		return s.doQuotaList(ctx)
	case "quota.refresh":
		return s.doQuotaRefresh(ctx, params)
	case "relay.info":
		return s.relayInfo(*dev), nil
	case "push.get":
		return s.PushState(), nil
	case "push.set":
		return s.doPushSet(params)
	case "push.test":
		if err := s.TestPush(ctx); err != nil {
			if errors.Is(err, ErrPushOff) {
				return nil, errCode(CodeBadInput, err.Error())
			}
			return nil, mapSourceErr(err)
		}
		return s.PushState(), nil
	case "files.info":
		return s.filesInfo(), nil
	case "files.put.start":
		return s.filesPutStart(c, params)
	case "files.put.chunk":
		return s.filesPutChunk(c, params)
	case "files.put.finish":
		return s.filesPutFinish(c, params)
	case "files.put.cancel":
		return s.filesPutCancel(c, params)
	case "files.list":
		return s.filesList()
	case "files.get.chunk":
		return s.filesGetChunk(params)
	}
	return s.unknownMethod(method)
}

// RelayInfo：relay.info 的结果。手机在能直连的时候记下它，离开局域网后经中继连回来。
//
// AccessSecret 是用户自己的中继运营方口令（不是供应商 API Key / CLI 令牌）：手机连中继时也要带它，
// 所以只在中继开着时、只发给已认证的设备。relayKey 不在这里（配对时一次性给手机，之后不再下发）。
type RelayInfo struct {
	// Enabled：电脑这边开着中继、而且这台设备配对时拿到了中继密钥（= 手机可以走中继）
	Enabled      bool   `json:"enabled"`
	URL          string `json:"url,omitempty"`
	AccessSecret string `json:"accessSecret,omitempty"`
	// Mailbox：这台设备的邮箱名（公开值，手机拿来核对自己存的那份）
	Mailbox string `json:"mailbox,omitempty"`
}

// relayInfo：中继关着 / 这台设备没有中继密钥 → {enabled:false}，什么都不给
func (s *Service) relayInfo(dev Device) RelayInfo {
	s.mu.Lock()
	r := s.relay
	s.mu.Unlock()
	if !r.Enabled || r.URL == "" || dev.RelayMailbox == "" {
		return RelayInfo{}
	}
	return RelayInfo{Enabled: true, URL: r.URL, AccessSecret: relayAccessSecret(), Mailbox: dev.RelayMailbox}
}

type pushSetParams struct {
	Enabled bool    `json:"enabled"`
	URL     string  `json:"url"`
	Token   *string `json:"token,omitempty"`
}

func (s *Service) doPushSet(params json.RawMessage) (any, error) {
	if len(params) == 0 {
		return nil, errCode(CodeBadInput, "enabled and url are required")
	}
	var keys map[string]json.RawMessage
	if err := json.Unmarshal(params, &keys); err != nil {
		return nil, errCode(CodeBadInput, "enabled and url are required")
	}
	for _, k := range []string{"enabled", "url"} {
		v, ok := keys[k]
		if !ok {
			return nil, errCode(CodeBadInput, "enabled and url are required")
		}
		trimmed := strings.TrimSpace(string(v))
		if trimmed == "" || trimmed == "null" {
			return nil, errCode(CodeBadInput, "enabled and url are required")
		}
	}
	var in pushSetParams
	if err := json.Unmarshal(params, &in); err != nil {
		return nil, errCode(CodeBadInput, "enabled and url are required")
	}
	if err := s.SetPush(in.Enabled, in.URL, in.Token); err != nil {
		switch {
		case errors.Is(err, ErrPushURL), errors.Is(err, ErrPushNeedsURL), errors.Is(err, ErrPushToken):
			return nil, errCode(CodeBadInput, err.Error())
		}
		return nil, mapSourceErr(err)
	}
	return s.PushState(), nil
}

// handlePair：配对是连接上唯一不需要设备凭据的方法；成功即返回凭据并结束这次连接。
func (s *Service) handlePair(ctx context.Context, params json.RawMessage) (any, error) {
	if !s.Enabled() {
		return nil, errCode(CodeForbidden, "phone access is off")
	}
	var in pairCompleteParams
	if len(params) == 0 || json.Unmarshal(params, &in) != nil {
		return nil, errCode(CodeBadInput, "pairing secret is required")
	}
	if len(in.Secret) > 256 {
		return nil, errCode(CodeBadInput, "pairing secret is required")
	}
	wasOpen := s.pairing.active(s.now()) > 0
	ok, digest := s.pairing.consume(in.Secret, s.now())
	if !ok {
		if wasOpen {
			s.changed()
		}
		return nil, errCode(CodeUnauthorized, "pairing link is expired or already used")
	}
	dev, token, relay, err := s.devices.issue(cleanName(in.Name), digest)
	if err != nil {
		return nil, errCode(CodeInternal, "could not store the device credential")
	}
	s.changed()
	s.refreshRelay() // 中继开着时，新配对的设备也要有自己的 worker
	return PairResult{Device: dev, Token: token, Protocol: ProtocolVersion, Relay: relay}, nil
}

// beginPairOffer：短码配对入口。校验短码后立刻在设置页展示待确认设备，
// 本方法在一条 goroutine 里等到电脑确认 / 拒绝 / 取消 / 过期才写回结果。
// 匹配成功也不会在此时签发令牌。调用方（conn.loop）不可阻塞读循环：本函数只做登记并启动等待。
func (s *Service) beginPairOffer(ctx context.Context, c *conn, reqID string, params json.RawMessage) error {
	if !s.Enabled() {
		return errCode(CodeForbidden, "phone access is off")
	}
	var in pairOfferParams
	if len(params) == 0 || json.Unmarshal(params, &in) != nil {
		return errCode(CodeBadInput, "pairing code is required")
	}
	code, ok := NormalizeShortCode(in.Code)
	if !ok {
		return errCode(CodeBadInput, "pairing code is required")
	}
	wasOpen := s.short.active(s.now()) > 0
	p, err := s.short.offer(code, cleanName(in.Name), c, reqID, s.now())
	if err != nil {
		if wasOpen && s.short.active(s.now()) == 0 {
			s.changed()
		}
		return err
	}
	s.changed()
	go s.waitShortDecision(ctx, c, p)
	return nil
}

// waitShortDecision：等到电脑决定，或短码按注入时钟过期，或连接断开。
// 用轮询对账 s.now()，这样测试里的假时钟 Advance 也能让短码过期。
func (s *Service) waitShortDecision(ctx context.Context, c *conn, p *shortPending) {
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			s.abortShortOffer(c)
			return
		case d := <-p.done:
			if d.err != nil {
				c.sendErr(p.reqID, d.err)
				return
			}
			c.send(serverFrame{ID: p.reqID, Result: d.result})
			c.cancel() // 一次性：签发后断开，手机用 token 重连
			return
		case <-ticker.C:
			if exp := s.short.expire(s.now()); exp != nil {
				if exp == p {
					exp.finish(nil, errShortCodeBad)
					s.changed()
				} else {
					// 过期的是别人的请求（不应发生）；把当前这条也结束掉
					exp.finish(nil, errShortCodeBad)
					s.changed()
				}
				// finish 会走上面的 done 分支；若已经 finish 过则下轮会收到
			}
		}
	}
}

// cleanName：手机自报的名字只当显示用：去掉控制字符、压掉空白、限长。
func cleanName(name string) string {
	var b []byte
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b = append(b, string(r)...)
	}
	name = strings.Join(strings.Fields(string(b)), " ")
	if len(name) > 64 {
		name = name[:64]
	}
	return name
}
