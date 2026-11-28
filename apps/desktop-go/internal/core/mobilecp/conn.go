package mobilecp

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"sync/atomic"

	"github.com/coder/websocket"
)

// conn：一条手机连接。认证在握手前完成：dev != nil 表示已带设备 token；
// 否则只允许 pair.complete（成功了这条连接就结束，手机用拿到的 token 重新连）。
type conn struct {
	s   *Service
	ws  *websocket.Conn
	dev *Device // nil = 只在配对
	// reason：这条连接走的路（hello.reachability：lan / tunnel / loopback；只用于显示，不参与认证）
	reason string
	cancel context.CancelFunc
	frames chan []byte

	wmu sync.Mutex // 写帧串行
	// live：当前订阅的会话（切片 2；一条连接一个会话）。只经 atomic 读写，推送方不用拿锁。
	live atomic.Value // string
}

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
	// ctx 用连接自己的：写失败（已断开）由读循环收尾
	_ = c.ws.Write(context.Background(), websocket.MessageText, b)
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
	c.ws.SetReadLimit(maxFrameBytes)
	for {
		typ, b, err := c.ws.Read(ctx)
		if err != nil {
			return
		}
		if typ != websocket.MessageText {
			continue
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
		if c.dev == nil && f.Method != "pair.complete" {
			c.sendErr(f.ID, errNotAuthed)
			continue
		}
		var out any
		if f.Method == "pair.complete" && c.dev == nil {
			out, err = c.s.handlePair(ctx, f.Params)
			if err == nil {
				c.send(serverFrame{ID: f.ID, Result: out})
				c.cancel() // 一次性：配对成功即断开，手机用 token 重连
				return
			}
			c.sendErr(f.ID, err)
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
			// 手机撤销了自己：响应发出后断开
			c.cancel()
			return
		}
	}
}
