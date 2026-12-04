package mobilecp

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"
	"time"
)

const sendWriteTimeout = 10 * time.Second

// conn：一条手机连接。认证在握手前完成：dev != nil 表示已带设备 token；
// 否则只允许 pair.complete / pair.offer（短码要等电脑确认才签发令牌；成功后这条连接结束，手机用拿到的 token 重新连）。
type conn struct {
	s *Service
	// t：底下的消息管道（直连 WebSocket 或可选中继，见 transport.go）
	t   transport
	dev atomic.Pointer[Device] // nil = 只在配对
	// reason：这条连接走的路（hello.reachability：lan / tunnel / relay / loopback；只用于显示，不参与认证）
	reason string
	// relay：这条逻辑连接在中继上（见 relay.go）。dev == nil 时只允许 relay.auth；中继上不做配对。
	relay bool
	// relayDevID：中继逻辑连接所属的设备（worker 的）；relay.auth 的 token 必须属于它
	relayDevID string
	ctx        context.Context
	cancel     context.CancelFunc

	wmu sync.Mutex // 写帧串行
	// live：当前订阅的会话（切片 2；一条连接一个会话）。只经 atomic 读写，推送方不用拿锁。
	live atomic.Value // string
}

func (c *conn) device() *Device { return c.dev.Load() }

func (c *conn) setDevice(d *Device) { c.dev.Store(d) }

// push：服务端主动推一帧（订阅会话的实时事件）。连接已经断开时由读循环收尾，这里静默丢弃。
func (c *conn) push(f serverFrame) { c.send(f) }

// subscribe：这条连接现在只订阅 id 的实时事件。
func (c *conn) subscribe(id string) { c.live.Store(id) }

// subscribed：当前订阅的会话 id（没订阅为空）。
func (c *conn) subscribed() string {
	s, _ := c.live.Load().(string)
	return s
}

func (c *conn) send(f serverFrame) {
	f.V = ProtocolVersion
	b, err := json.Marshal(f)
	if err != nil {
		return
	}
	c.wmu.Lock()
	defer c.wmu.Unlock()
	base := c.ctx
	if base == nil {
		base = context.Background()
	}
	wctx, wcancel := context.WithTimeout(base, sendWriteTimeout)
	defer wcancel()
	if err := c.t.Write(wctx, b); err != nil {
		if c.cancel != nil {
			c.cancel()
		}
	}
}

func (c *conn) sendErr(id string, err error) {
	code, msg := CodeInternal, "internal error"
	var pe *Error
	if errors.As(err, &pe) {
		code, msg = pe.Code, pe.Message
	}
	c.send(serverFrame{ID: id, Error: &errorPayload{Code: code, Message: msg}})
}

// loop：逐帧读；请求串行处理。订阅会话的实时事件由真相源（SourceEvent）在别的 goroutine 上并发推，
// 写帧由 wmu 串行。
func (c *conn) loop(ctx context.Context) {
	defer c.s.sessions.hub.unsubscribe(c) // 连接结束就不再往这里推
	// 下层的帧读完 = 连接结束：通知传输（直连 = 关掉 socket，让中继 / 手机上立刻知道；中继上
	// 只结束这条逻辑连接，见 relayTransport.Close）
	defer c.t.Close()
	defer c.s.abortShortOffer(c)
	defer c.s.files.abortConn(c)
	defer c.s.imgUploads.abortConn(c)
	for {
		b, err := c.t.Read(ctx)
		if err != nil {
			return
		}
		var f clientFrame
		if json.Unmarshal(b, &f) != nil || f.ID == "" || f.Method == "" {
			// 坏帧：能给 id 就回错误，否则直接结束（对话方不守规矩）
			if f.ID != "" {
				c.sendErr(f.ID, errCode(CodeBadInput, "expected {id, method, params}"))
			}
			continue
		}
		if f.V != 0 && f.V != ProtocolVersion {
			c.sendErr(f.ID, errCode(CodeBadInput, "unsupported protocol version"))
			continue
		}
		if c.relay && isPairingMethod(f.Method) {
			// 中继上没有配对：新手机必须先经局域网配对链接或短码拿到 token + relayKey，再用 relay.auth 认证
			c.sendErr(f.ID, errNoPairOverRelay)
			continue
		}
		if c.relay && f.Method == relayAuthMethod && c.device() == nil {
			// 中继上的第一条会话：设备 token 只认这台 worker 自己的设备（同一邮箱就是这一台手机）
			err := c.s.handleRelayAuth(c, f.Params)
			if err != nil {
				c.sendErr(f.ID, err)
				c.cancel()
				return
			}
			c.send(serverFrame{ID: f.ID, Result: map[string]any{"ok": true}})
			continue
		}
		if c.device() == nil && !isPairingMethod(f.Method) {
			c.sendErr(f.ID, errNotAuthed)
			continue
		}
		var out any
		if f.Method == "pair.complete" && c.device() == nil {
			out, err = c.s.handlePair(ctx, f.Params)
			if err == nil {
				c.send(serverFrame{ID: f.ID, Result: out})
				c.cancel() // 一次性：配对成功即断开，手机用 token 重连
				return
			}
			c.sendErr(f.ID, err)
			continue
		}
		if f.Method == "pair.offer" && c.device() == nil {
			// 登记后立刻返回读循环：结果在电脑确认（或拒绝 / 过期 / 断开）后由 waiter 写回
			if err := c.s.beginPairOffer(ctx, c, f.ID, f.Params); err != nil {
				c.sendErr(f.ID, err)
			}
			continue
		}
		out, err = c.s.dispatch(ctx, c, f.Method, f.Params)
		if err != nil {
			c.sendErr(f.ID, err)
			continue
		}
		// 撤销的结果先把 self 摘掉再发（它不是协议字段）；摘出来的 self 只用来决定响应后是否断开
		self := false
		if r, ok := out.(revokeResult); ok {
			self = r.Self
			r.Self = false
			out = r
		}
		c.send(serverFrame{ID: f.ID, Result: out})
		if self {
			// 手机撤销了自己：响应发出后断开；中继 worker 也在响应之后再停（先停会把响应一起丢掉）
			c.cancel()
			c.s.refreshRelay()
			return
		}
	}
}
