package contract

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
)

func unmarshalTypedInput[In any](raw json.RawMessage, in *In) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(trimmed, in); err != nil {
		return &Error{Code: "INVALID_INPUT", Message: err.Error()}
	}
	return nil
}

// CallTyped 使用契约生成的 CallSpec 注册强类型 query / mutation 处理函数。
// 编译期锁定入参 In 与出参 Out 类型，并在反序列化阶段天然剥离未声明的冗余字段。
func CallTyped[In, Out any](r *Router, spec gen.CallSpec[In, Out], fn func(context.Context, Caller, In) (Out, error)) {
	r.Call(spec.Name, func(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
		var in In
		if err := unmarshalTypedInput(raw, &in); err != nil {
			return nil, err
		}
		return fn(ctx, c, in)
	})
}

// StreamTyped 使用契约生成的 StreamSpec 注册强类型 stream 处理函数。
func StreamTyped[In, Chunk, Out any](r *Router, spec gen.StreamSpec[In, Chunk, Out], fn func(context.Context, Caller, In, func(Chunk) error) (Out, error)) {
	r.Stream(spec.Name, func(ctx context.Context, c Caller, raw json.RawMessage, emit func(any) error) (any, error) {
		var in In
		if err := unmarshalTypedInput(raw, &in); err != nil {
			return nil, err
		}
		return fn(ctx, c, in, func(chunk Chunk) error {
			return emit(chunk)
		})
	})
}
