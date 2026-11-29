package contract

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
)

func unmarshalTypedInput[In any](raw json.RawMessage, in *In) error {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil
	}
	if err := json.Unmarshal(trimmed, in); err != nil {
		return &Error{Code: "BAD_INPUT", Message: err.Error()}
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

// CallTypedWithRaw 与 CallTyped 相同，但保留原始 raw JSON 供极少数需区分字段「未传 / null / 设值」三态的接口使用。
func CallTypedWithRaw[In, Out any](r *Router, spec gen.CallSpec[In, Out], fn func(context.Context, Caller, In, json.RawMessage) (Out, error)) {
	r.Call(spec.Name, func(ctx context.Context, c Caller, raw json.RawMessage) (any, error) {
		var in In
		if err := unmarshalTypedInput(raw, &in); err != nil {
			return nil, err
		}
		return fn(ctx, c, in, raw)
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

// DecodeBytes 将契约线上协议编码的 Uint8Array（{"$u8":"<base64>"} 或字节切片）解码为 []byte。
func DecodeBytes(v any) ([]byte, error) {
	if v == nil {
		return nil, nil
	}
	switch x := v.(type) {
	case []byte:
		return x, nil
	case Bytes:
		return []byte(x), nil
	case map[string]any:
		raw, ok := x["$u8"]
		if !ok {
			return nil, &Error{Code: "BAD_INPUT", Message: "missing $u8 field in binary payload"}
		}
		b64, ok := raw.(string)
		if !ok {
			return nil, &Error{Code: "BAD_INPUT", Message: "$u8 field must be a base64 string"}
		}
		b, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, &Error{Code: "BAD_INPUT", Message: err.Error()}
		}
		return b, nil
	case map[string]string:
		b64, ok := x["$u8"]
		if !ok {
			return nil, &Error{Code: "BAD_INPUT", Message: "missing $u8 field in binary payload"}
		}
		b, err := base64.StdEncoding.DecodeString(b64)
		if err != nil {
			return nil, &Error{Code: "BAD_INPUT", Message: err.Error()}
		}
		return b, nil
	case string:
		b, err := base64.StdEncoding.DecodeString(x)
		if err != nil {
			return nil, &Error{Code: "BAD_INPUT", Message: err.Error()}
		}
		return b, nil
	default:
		return nil, &Error{Code: "BAD_INPUT", Message: fmt.Sprintf("invalid binary payload type %T", v)}
	}
}

// NonNilSlice 确保空切片序列化为 JSON [] 而非 null。
func NonNilSlice[T any](s []T) []T {
	if s == nil {
		return []T{}
	}
	return s
}

// Transcode 将内部动态对象或领域结构体安全转换为契约生成的强类型输出 Out。
func Transcode[Out any](v any) (Out, error) {
	var out Out
	if v == nil {
		return out, nil
	}
	b, err := json.Marshal(v)
	if err != nil {
		return out, err
	}
	if err := json.Unmarshal(b, &out); err != nil {
		return out, err
	}
	return out, nil
}
