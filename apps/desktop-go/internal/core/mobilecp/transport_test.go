package mobilecp

import (
	"context"
	"encoding/json"
	"errors"
	"sync"
	"testing"
	"time"
)

// memTransport：内存里的消息管道（测试 conn.loop 不依赖 WebSocket：中继走的就是这条路）。
type memTransport struct {
	in     chan []byte
	mu     sync.Mutex
	out    [][]byte
	closed chan struct{}
	once   sync.Once
}

func newMemTransport() *memTransport {
	return &memTransport{in: make(chan []byte, 8), closed: make(chan struct{})}
}

func (m *memTransport) Read(ctx context.Context) ([]byte, error) {
	select {
	case b := <-m.in:
		return b, nil
	case <-m.closed:
		return nil, errors.New("closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (m *memTransport) Write(_ context.Context, b []byte) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.out = append(m.out, append([]byte(nil), b...))
	return nil
}

func (m *memTransport) Close() { m.once.Do(func() { close(m.closed) }) }

func (m *memTransport) waitOut(t *testing.T, n int) [][]byte {
	t.Helper()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		m.mu.Lock()
		if len(m.out) >= n {
			out := append([][]byte(nil), m.out...)
			m.mu.Unlock()
			return out
		}
		m.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatalf("waited for %d frames", n)
	return nil
}

func TestConnLoopOverMemTransport(t *testing.T) {
	s, _ := newTestService(t, true)
	dev := &Device{ID: "dev-mem", Name: "mem"}
	mt := newMemTransport()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	c := &conn{s: s, t: mt, dev: dev, reason: "relay", cancel: cancel, frames: make(chan []byte, 16)}
	done := make(chan struct{})
	go func() { c.loop(ctx); close(done) }()

	mt.in <- []byte(`{"v":1,"id":"1","method":"hello"}`)
	mt.in <- []byte(`not json`) // 坏帧：没有 id，忽略，不断开
	mt.in <- []byte(`{"v":1,"id":"2","method":"pair.complete","params":{"secret":"x"}}`)
	out := mt.waitOut(t, 2)

	var hello struct {
		ID     string `json:"id"`
		Result Hello  `json:"result"`
	}
	if err := json.Unmarshal(out[0], &hello); err != nil || hello.ID != "1" {
		t.Fatalf("hello frame = %s (%v)", out[0], err)
	}
	if hello.Result.Reachability != "relay" {
		t.Fatalf("hello.reachability = %q, want relay (from conn.reason)", hello.Result.Reachability)
	}
	// 已认证的连接上 pair.complete 不是配对入口：走 dispatch，按未知方法回错误
	var second struct {
		ID    string          `json:"id"`
		Error json.RawMessage `json:"error"`
	}
	if err := json.Unmarshal(out[1], &second); err != nil || second.ID != "2" || len(second.Error) == 0 {
		t.Fatalf("pair.complete on an authenticated conn = %s (%v)", out[1], err)
	}

	mt.Close()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("conn.loop did not stop after the transport closed")
	}
}
