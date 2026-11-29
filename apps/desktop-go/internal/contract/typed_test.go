package contract

import (
	"context"
	"encoding/json"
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

	// 3. 非法 JSON / 类型不匹配返回 BAD_INPUT
	frBad := callRouter(t, r, "call", "project.create", `{"primary":123}`)
	if frBad.T != "err" || frBad.Error == nil || frBad.Error.Code != "BAD_INPUT" {
		t.Fatalf("expected BAD_INPUT, got %+v", frBad)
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

func TestLooseObjectAndTypedHelpers(t *testing.T) {
	// 1. looseObject 无损保留未声明字段，且具名字段优先
	out, err := Transcode[gen.HarnessPreviewOpenOutput](map[string]any{
		"ok":       true,
		"path":     "a.go",
		"customId": 42,
		"nested":   map[string]any{"x": "y"},
	})
	if err != nil {
		t.Fatalf("transcode loose output: %v", err)
	}
	if !out.Ok || out.Path == nil || *out.Path != "a.go" || string(out.Extra["customId"]) != "42" {
		t.Fatalf("unexpected transcoded loose output: %+v", out)
	}
	b, err := json.Marshal(out)
	if err != nil {
		t.Fatalf("marshal loose output: %v", err)
	}
	var m map[string]any
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatalf("unmarshal marshaled output: %v", err)
	}
	if m["customId"] != float64(42) || m["path"] != "a.go" {
		t.Fatalf("extra field lost in roundtrip: %+v", m)
	}

	// 2. .nullable() 基础类型指针还原
	var lc gen.HarnessTabLongContextInput
	if err := json.Unmarshal([]byte(`{"id":"t1","on":null}`), &lc); err != nil {
		t.Fatalf("unmarshal nullable bool: %v", err)
	}
	if lc.On != nil {
		t.Fatalf("expected nil *bool for null, got %v", *lc.On)
	}

	// 3. CallTypedWithRaw + DecodeBytes + NonNilSlice
	rawBytes, err := DecodeBytes(map[string]any{"$u8": "AQID"})
	if err != nil || len(rawBytes) != 3 || rawBytes[0] != 1 || rawBytes[2] != 3 {
		t.Fatalf("DecodeBytes failed: %v, %v", rawBytes, err)
	}
	if s := NonNilSlice[string](nil); s == nil || len(s) != 0 {
		t.Fatalf("NonNilSlice failed: %#v", s)
	}

	r := NewRouter()
	var sawRaw string
	CallTypedWithRaw(r, gen.ProcHarnessTabSource, func(_ context.Context, _ Caller, in gen.HarnessTabSourceInput, raw json.RawMessage) (gen.HarnessTabSourceOutput, error) {
		sawRaw = string(raw)
		return gen.HarnessTabSourceOutput{
			Id:      in.Id,
			Title:   "T",
			Backend: "claude",
			Cwd:     "/tmp",
			Status:  "idle",
		}, nil
	})
	fr := callRouter(t, r, "call", "harness.tabSource", `{"id":"t1","source":"official","accountId":null}`)
	if fr.T != "res" || sawRaw == "" {
		t.Fatalf("CallTypedWithRaw failed: %+v raw=%q", fr, sawRaw)
	}
}
