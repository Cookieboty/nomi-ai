package contract

import (
	"context"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
)

func callRouter(t *testing.T, r *Router, kind, name, inputJSON string) ServerFrame {
	t.Helper()
	ch := make(chan ServerFrame, 8)
	s := r.NewSession(context.Background(), Caller{Surface: "chat"}, func(f ServerFrame) { ch <- f })
	defer s.Close()
	s.Handle([]byte(`{"t":"req","id":"1","kind":"` + kind + `","name":"` + name + `","input":` + inputJSON + `}`))
	select {
	case f := <-ch:
		return f
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for %s", name)
		return ServerFrame{}
	}
}

func TestCallTyped(t *testing.T) {
	r := NewRouter()
	var gotInput gen.ProjectCreateInput
	CallTyped(r, gen.ProcProjectCreate, func(_ context.Context, _ Caller, in gen.ProjectCreateInput) (gen.ProjectCreateOutput, error) {
		gotInput = in
		return gen.ProjectCreateOutput{
			Id:      "p1",
			Name:    "demo",
			Primary: in.Primary,
			Folders: []string{},
		}, nil
	})

	// 1. 正常入参 + 冗余未知字段剥离
	fr := callRouter(t, r, "call", "project.create", `{"primary":"/tmp/work","delegation":{"sandboxGrants":["ssh"]}}`)
	if fr.T != "res" {
		t.Fatalf("expected res, got %+v", fr)
	}
	if gotInput.Primary != "/tmp/work" || gotInput.Name != nil {
		t.Fatalf("unexpected decoded input: %+v", gotInput)
	}

	// 2. 空入参 / null（用于无必选参数过程）
	CallTyped(r, gen.ProcProjectList, func(_ context.Context, _ Caller, _ any) ([]gen.ProjectListOutputItem, error) {
		return []gen.ProjectListOutputItem{}, nil
	})
	frList := callRouter(t, r, "call", "project.list", `null`)
	if frList.T != "res" {
		t.Fatalf("expected res for null input, got %+v", frList)
	}

	// 3. 非法 JSON / 类型不匹配返回 INVALID_INPUT
	frBad := callRouter(t, r, "call", "project.create", `{"primary":123}`)
	if frBad.T != "err" || frBad.Error == nil || frBad.Error.Code != "INVALID_INPUT" {
		t.Fatalf("expected INVALID_INPUT, got %+v", frBad)
	}
}

func TestStreamTyped(t *testing.T) {
	r := NewRouter()
	StreamTyped(r, gen.ProcAiChatStream, func(_ context.Context, _ Caller, in gen.AiChatStreamInput, emit func(gen.AiChatStreamChunkT) error) (any, error) {
		msg := ""
		if len(in.Messages) > 0 {
			msg = in.Messages[0].Content
		}
		if err := emit([]byte(`{"type":"text","content":"hi:` + msg + `"}`)); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true}, nil
	})

	ch := make(chan ServerFrame, 8)
	s := r.NewSession(context.Background(), Caller{Surface: "chat"}, func(f ServerFrame) { ch <- f })
	defer s.Close()
	s.Handle([]byte(`{"t":"req","id":"s1","kind":"stream","name":"ai.chat.stream","input":{"messages":[{"role":"user","content":"hello"}]}}`))

	var frames []ServerFrame
	for len(frames) < 2 {
		select {
		case f := <-ch:
			frames = append(frames, f)
		case <-time.After(2 * time.Second):
			t.Fatal("timeout waiting for stream frames")
		}
	}
	if frames[0].T != "chunk" || frames[1].T != "end" {
		t.Fatalf("unexpected stream frames: %+v", frames)
	}
}
