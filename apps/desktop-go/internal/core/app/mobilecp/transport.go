package mobilecp

import (
	"context"
	"sync"

	"github.com/coder/websocket"
)

// transport：一条 mobilecp.v1 连接底下的「消息管道」。conn.loop 只认它：一次 Read 一条完整的
// JSON 消息，一次 Write 发一条。直连（局域网 / 用户自备通道）是 wsTransport；可选中继是
// relayTransport（见 relay.go），解密之后交给 conn.loop 的还是同样的 mobilecp.v1 字节。
type transport interface {
	// Read：下一条消息（明文 JSON）。出错 = 连接结束。
	Read(ctx context.Context) ([]byte, error)
	// Write：发一条消息（明文 JSON）。
	Write(ctx context.Context, msg []byte) error
	// Close：立刻断开（可重复调用）。
	Close()
}

// wsTransport：直连的 WebSocket。只收文本消息（二进制帧照旧忽略），上限 maxFrameBytes。
type wsTransport struct {
	ws   *websocket.Conn
	once sync.Once
}

func newWSTransport(ws *websocket.Conn) *wsTransport {
	ws.SetReadLimit(maxFrameBytes)
	return &wsTransport{ws: ws}
}

func (t *wsTransport) Read(ctx context.Context) ([]byte, error) {
	for {
		typ, b, err := t.ws.Read(ctx)
		if err != nil {
			return nil, err
		}
		if typ == websocket.MessageText {
			return b, nil
		}
	}
}

func (t *wsTransport) Write(ctx context.Context, msg []byte) error {
	return t.ws.Write(ctx, websocket.MessageText, msg)
}

func (t *wsTransport) Close() { t.once.Do(func() { _ = t.ws.CloseNow() }) }
