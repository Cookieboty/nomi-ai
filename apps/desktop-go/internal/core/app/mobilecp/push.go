package mobilecp

// push.go：可选的推送提醒（默认关），只发到用户自己的 ntfy 服务器。
//
// 只说「有事需要你」，不带任何会话内容：推送正文是固定的几句提示（有操作在等你批准 / 一个会话这一轮完成了 /
// 推送测试），没有会话标题、消息、工具参数、会话 id、电脑名或地址。Click 只是不带会话 id 的通用深链接
//（nomi-phone://needs-you 或 nomi-phone://open），点开后手机自己连回电脑再找待处理的会话。点开提醒之后，手机
// 照样要经局域网 / 自建通道 / 用户自己的中继连回电脑，用设备凭据认证才能看到内容——推送不是控制通道，也不是真相源。
//
// 设置：settings.json 的 mobileCp.push = {"enabled": bool, "url": "https://ntfy.example.com/<topic>"}；
// ntfy 的访问令牌（可选）只进系统钥匙串（条目 mobile-control-push-token）。
//
// APNs / FCM：这一版没有实现。它们只能经用户自己的中继转发（中继持有用户自己的推送凭据），绝不经过
// Nomi 的服务器；见 docs/features/mobile-control-reachability.md 的推送一节。

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/zalando/go-keyring"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
)

// keyringPushToken：ntfy 访问令牌在钥匙串里的条目名
const keyringPushToken = "mobile-control-push-token"

const (
	maxPushURL   = 512
	maxPushToken = 256
	// pushTimeout：一次推送请求的超时
	pushTimeout = 10 * time.Second
	// pushTurnGap：同一个会话两次「这一轮完成了」之间至少隔多久
	pushTurnGap = 60 * time.Second
	// pushMinGap：任意两次推送之间至少隔多久（防止一大串批准卡刷屏）
	pushMinGap = 5 * time.Second
)

// 推送的种类（PushStatus.LastKind 里也是这几个）
const (
	PushApproval = "approval"
	PushTurnDone = "turnDone"
	PushTest     = "test"
)

var (
	// ErrPushURL：推送地址不合法
	ErrPushURL = errors.New("push url must be https://host[:port]/<topic> (http:// only for localhost)")
	// ErrPushNeedsURL：打开推送却没给地址
	ErrPushNeedsURL = errors.New("push url is required to enable push")
	// ErrPushToken：访问令牌只能是令牌字符
	ErrPushToken = errors.New("push token must be 1-256 characters of [A-Za-z0-9._~-]")
	// ErrPushOff：推送没开（测试推送用）
	ErrPushOff = errors.New("push is off")
)

var pushTopicRE = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// PushSettings：settings.json 里的推送分区
type PushSettings struct {
	Enabled bool   `json:"enabled"`
	URL     string `json:"url"`
}

// PushState：设置页看到的推送（不含令牌本身）
type PushState struct {
	Enabled  bool   `json:"enabled"`
	URL      string `json:"url"`
	HasToken bool   `json:"hasToken"`
	// LastSentAt：最近一次成功推送的毫秒时间戳（0 = 还没有）
	LastSentAt int64 `json:"lastSentAt"`
	// LastError：最近一次失败的类别（"http 401" / "timeout" / "connection error"），成功后清空
	LastError string `json:"lastError"`
}

// CleanPushURL：规范化 ntfy 主题地址。空 = 没设。https://（http:// 只给本机回环）+ 恰好一段主题路径；
// 不能带用户名密码、查询串或片段。
func CleanPushURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > maxPushURL {
		return "", ErrPushURL
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Opaque != "" || u.ForceQuery {
		return "", ErrPushURL
	}
	scheme := strings.ToLower(u.Scheme)
	host := strings.ToLower(u.Hostname())
	switch scheme {
	case "https":
	case "http":
		if host != "localhost" {
			if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
				return "", ErrPushURL
			}
		}
	default:
		return "", ErrPushURL
	}
	topic := strings.Trim(u.Path, "/")
	if !pushTopicRE.MatchString(topic) {
		return "", ErrPushURL
	}
	return scheme + "://" + strings.ToLower(u.Host) + "/" + topic, nil
}

// loadPushSettings：写坏了一律按关闭
func loadPushSettings(top map[string]any) PushSettings {
	m, ok := top["push"].(map[string]any)
	if !ok {
		return PushSettings{}
	}
	raw, _ := m["url"].(string)
	clean, err := CleanPushURL(raw)
	if err != nil {
		return PushSettings{}
	}
	on, _ := m["enabled"].(bool)
	return PushSettings{Enabled: on && clean != "", URL: clean}
}

// SavePush：改 mobileCp.push（关闭且没有地址时删掉整个分区）
func (s *SettingsStore) SavePush(p PushSettings) error {
	return s.Update(func(next map[string]any) {
		if !p.Enabled && p.URL == "" {
			delete(next, "push")
			return
		}
		next["push"] = map[string]any{"enabled": p.Enabled, "url": p.URL}
	})
}

func pushToken() string {
	v, err := keyring.Get(hostports.GoProductName, keyringPushToken)
	if err != nil {
		return ""
	}
	return v
}

// pusher：推送的状态与节流（自己的锁，不碰 s.mu 以外的东西）
type pusher struct {
	mu       sync.Mutex
	cfg      PushSettings
	client   *http.Client
	lastSent time.Time // 最近一次发出（含失败）的时刻：全局节流
	sentAt   int64     // 最近一次成功的毫秒时间戳
	errText  string
	// status：每个会话上次看到的状态（只用来认出 running → idle 的那一下）
	status map[string]string
	// turnAt：每个会话上次推「这一轮完成了」的时刻
	turnAt map[string]time.Time
	// approvals：推过的批准卡（同一张卡只推一次）
	approvals map[string]struct{}
	wg        sync.WaitGroup
}

func newPusher(cfg PushSettings) *pusher {
	return &pusher{
		cfg: cfg,
		client: &http.Client{
			Timeout: pushTimeout,
			// 不跟随跳转：推送只发到用户填的那个地址
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
		status:    map[string]string{},
		turnAt:    map[string]time.Time{},
		approvals: map[string]struct{}{},
	}
}

// pushText：固定的提示文本（中英各一句；不含任何会话内容）
func pushText(kind string) (title, body, priority, tags string) {
	switch kind {
	case PushApproval:
		return "Nomi", "有一个操作在等你批准 · An action is waiting for your approval", "4", "bell"
	case PushTurnDone:
		return "Nomi", "一个会话这一轮完成了 · A session finished its turn", "3", "white_check_mark"
	default:
		return "Nomi", "推送测试 · Push test", "3", "test_tube"
	}
}

// pushClick：点开提醒时打开 App 的通用地址，不含会话 id 或其它内容。
func pushClick(kind string) string {
	if kind == PushApproval {
		return "nomi-phone://needs-you"
	}
	return "nomi-phone://open"
}

// SetPush：设置页的「推送提醒」。token：nil = 不改；"" = 删掉；其他 = 校验后写钥匙串。
func (s *Service) SetPush(enabled bool, rawURL string, token *string) error {
	clean, err := CleanPushURL(rawURL)
	if err != nil {
		return err
	}
	if enabled && clean == "" {
		return ErrPushNeedsURL
	}
	if token != nil && *token != "" && !validRelayAccessSecret(*token) {
		return ErrPushToken
	}
	prevTok, prevTokErr := "", error(nil)
	if token != nil {
		prevTok, prevTokErr = keyring.Get(hostports.GoProductName, keyringPushToken)
		if *token == "" {
			if err := keyring.Delete(hostports.GoProductName, keyringPushToken); err != nil && !errors.Is(err, keyring.ErrNotFound) {
				return err
			}
		} else if err := keyring.Set(hostports.GoProductName, keyringPushToken, *token); err != nil {
			return err
		}
	}
	next := PushSettings{Enabled: enabled, URL: clean}
	if err := s.settings.SavePush(next); err != nil {
		if token != nil {
			if prevTokErr == nil {
				_ = keyring.Set(hostports.GoProductName, keyringPushToken, prevTok)
			} else if errors.Is(prevTokErr, keyring.ErrNotFound) {
				_ = keyring.Delete(hostports.GoProductName, keyringPushToken)
			}
		}
		return err
	}
	p := s.pushes()
	p.mu.Lock()
	if p.cfg.URL != next.URL {
		p.errText, p.sentAt = "", 0
	}
	p.cfg = next
	if !next.Enabled {
		p.errText = ""
	}
	p.mu.Unlock()
	s.changed()
	return nil
}

// PushState：当前推送设置与最近一次的结果
func (s *Service) PushState() PushState {
	p := s.pushes()
	p.mu.Lock()
	defer p.mu.Unlock()
	return PushState{Enabled: p.cfg.Enabled, URL: p.cfg.URL, HasToken: pushToken() != "", LastSentAt: p.sentAt, LastError: p.errText}
}

// TestPush：设置页的「发一条测试推送」：同步发，返回失败原因（类别，不含对端文本）
func (s *Service) TestPush(ctx context.Context) error {
	p := s.pushes()
	p.mu.Lock()
	cfg := p.cfg
	p.mu.Unlock()
	if !cfg.Enabled || cfg.URL == "" {
		return ErrPushOff
	}
	return s.sendPush(ctx, cfg, PushTest)
}

func (s *Service) pushes() *pusher {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.push == nil {
		s.push = newPusher(PushSettings{})
	}
	return s.push
}

// pushFromEvent：真相源的事件 → 要不要推。只在推送开着、允许手机连接、至少有一台已配对的手机、
// 并且没有手机正连着看这个会话（看着的人在页面里就看到了）时推。
//
// 只看两种事件：新的批准卡（同一张只推一次）与会话从 running 变成 idle（这一轮完成了，同一会话 60 秒内
// 只推一次）。任意两次推送至少隔 5 秒。消息流（session.message）不触发推送。
func (s *Service) pushFromEvent(sessionID string, ev SourceEvent) {
	if ev.Type != EventApproval && ev.Type != EventQuestion && ev.Type != EventUpdate {
		return
	}
	p := s.pushes()
	var kind string
	p.mu.Lock()
	cfg := p.cfg
	switch ev.Type {
	case EventApproval:
		key := sessionID + "\x00" + ev.Approval.ID
		if _, seen := p.approvals[key]; !seen && ev.Approval.ID != "" {
			p.approvals[key] = struct{}{}
			if len(p.approvals) > 4096 {
				p.approvals = map[string]struct{}{key: {}}
			}
			kind = PushApproval
		}
	case EventQuestion:
		key := sessionID + "\x00q:" + ev.Question.ID
		if _, seen := p.approvals[key]; !seen && ev.Question.ID != "" {
			p.approvals[key] = struct{}{}
			if len(p.approvals) > 4096 {
				p.approvals = map[string]struct{}{key: {}}
			}
			kind = PushApproval
		}
	case EventUpdate:
		st := ev.Summary.Status
		prev := p.status[sessionID]
		if st != "" {
			p.status[sessionID] = st
			if len(p.status) > 4096 {
				p.status = map[string]string{sessionID: st}
			}
		}
		if prev == StatusRunning && st == StatusIdle && s.now().Sub(p.turnAt[sessionID]) >= pushTurnGap {
			kind = PushTurnDone
		}
	}
	p.mu.Unlock()
	if kind == "" || !s.Enabled() {
		return
	}
	// 默认向未在观看该会话的已认证在线手机直接下发应用内实时提醒事件（不依赖 ntfy）。
	s.broadcastOtherSessions(sessionID, EventReminder, map[string]any{
		"type":      EventReminder,
		"sessionId": sessionID,
		"kind":      kind,
	})
	if !cfg.Enabled || cfg.URL == "" {
		return
	}
	// 这些检查要拿 s.mu：不在 p.mu 里做
	if len(s.devices.list()) == 0 || s.phoneWatching(sessionID) {
		return
	}
	now := s.now()
	p.mu.Lock()
	if !p.lastSent.IsZero() && now.Sub(p.lastSent) < pushMinGap {
		p.mu.Unlock()
		return
	}
	p.lastSent = now
	if kind == PushTurnDone {
		p.turnAt[sessionID] = now
	}
	p.wg.Add(1)
	p.mu.Unlock()
	go func() {
		defer p.wg.Done()
		ctx, cancel := context.WithTimeout(context.Background(), pushTimeout)
		defer cancel()
		_ = s.sendPush(ctx, cfg, kind)
	}()
}

// phoneWatching：有手机正订阅着这个会话
func (s *Service) phoneWatching(sessionID string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for c := range s.conns {
		if c.device() != nil && c.subscribed() == sessionID {
			return true
		}
	}
	return false
}

// sendPush：POST 到 ntfy 主题地址（正文是固定提示；令牌经 Authorization 头）。结果记进 PushState。
func (s *Service) sendPush(ctx context.Context, cfg PushSettings, kind string) error {
	title, body, priority, tags := pushText(kind)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, cfg.URL, strings.NewReader(body))
	if err != nil {
		return s.pushResult(cfg, ErrPushURL)
	}
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	req.Header.Set("Title", title)
	req.Header.Set("Priority", priority)
	req.Header.Set("Tags", tags)
	// Generic deep link only — never a session id, title, or host.
	req.Header.Set("Click", pushClick(kind))
	if tok := pushToken(); tok != "" {
		req.Header.Set("Authorization", "Bearer "+tok)
	}
	p := s.pushes()
	resp, err := p.client.Do(req)
	if err != nil {
		return s.pushResult(cfg, err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return s.pushResult(cfg, &pushHTTPError{status: resp.StatusCode})
	}
	return s.pushResult(cfg, nil)
}

type pushHTTPError struct{ status int }

func (e *pushHTTPError) Error() string { return "http " + strconv.Itoa(e.status) }

// pushResult：记下结果（设置换过了就不记旧地址的结果），状态变了才通知设置页
func (s *Service) pushResult(cfg PushSettings, err error) error {
	class := ""
	if err != nil {
		var he *pushHTTPError
		switch {
		case errors.As(err, &he):
			class = he.Error()
		case errors.Is(err, context.DeadlineExceeded):
			class = "timeout"
		case errors.Is(err, ErrPushURL):
			class = "bad url"
		default:
			class = "connection error"
		}
	}
	p := s.pushes()
	p.mu.Lock()
	if p.cfg.URL != cfg.URL {
		p.mu.Unlock()
		return pushErr(class)
	}
	prev := p.errText
	p.errText = class
	if class == "" {
		p.sentAt = s.now().UnixMilli()
	}
	p.mu.Unlock()
	if prev != class || class == "" {
		s.changed()
	}
	return pushErr(class)
}

func pushErr(class string) error {
	if class == "" {
		return nil
	}
	return errCode(CodeUnavailable, "push failed: "+class)
}

// waitPushes：等发出去的推送都结束（测试 / Stop 用）
func (s *Service) waitPushes() { s.pushes().wg.Wait() }
