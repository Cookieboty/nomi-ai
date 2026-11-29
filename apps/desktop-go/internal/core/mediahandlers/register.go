// Package mediahandlers：契约 media 域的语音输入 / 朗读部分：
// voice.* / tts.* / nav.openVoiceSettings。每个过程委派给服务的公开方法，事件由服务直接发布。
package mediahandlers

import (
	"context"
	"encoding/json"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/media/tts"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/media/voice"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// Deps：服务与宿主动作
type Deps struct {
	Voice  *voice.Service
	TTS    *tts.Service
	Mascot voice.MascotConfig
	Logf   func(string, ...any)
	// OpenVoiceSettings：显示对话窗口并导航到语音设置（nav.voiceSettingsRequested）
	OpenVoiceSettings func()

	streams *voiceStreams // 测试注入（voiceStreams 实例）
}

func bad(msg string) error { return &contract.Error{Code: "BAD_INPUT", Message: msg} }

func str(o *util.Obj, k string, required bool) (string, error) {
	switch v := o.Get(k).(type) {
	case string:
		return v, nil
	case nil, util.JSUndefined:
		if !required {
			return "", nil
		}
	}
	return "", bad(k + ": expected string")
}

func toUtilVal(v any) (any, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, bad(err.Error())
	}
	parsed, err := util.Parse(b)
	if err != nil {
		return nil, bad(err.Error())
	}
	return parsed, nil
}

func toUtilObj(v any) (*util.Obj, error) {
	parsed, err := toUtilVal(v)
	if err != nil {
		return nil, err
	}
	o, ok := parsed.(*util.Obj)
	if !ok {
		return nil, bad("expected object")
	}
	return o, nil
}

// Install 注册全部过程（surfaces 由 procs.Install 按生成表限制）
func Install(r *contract.Router, d Deps) {
	v, t := d.Voice, d.TTS

	// ── 语音输入 ──
	contract.CallTyped(r, gen.ProcVoiceState, func(context.Context, contract.Caller, gen.VoiceStateInputT) (gen.VoiceStateOutputT, error) {
		return contract.Transcode[gen.VoiceStateOutputT](v.State())
	})
	contract.CallTyped(r, gen.ProcVoiceSetSettings, func(_ context.Context, _ contract.Caller, in gen.VoiceSetSettingsInputT) (gen.VoiceSetSettingsOutputT, error) {
		o, err := toUtilObj(in)
		if err != nil {
			return gen.VoiceSetSettingsOutput{}, err
		}
		return contract.Transcode[gen.VoiceSetSettingsOutputT](v.SetSettings(o))
	})
	contract.CallTyped(r, gen.ProcVoiceAckCloud, func(context.Context, contract.Caller, gen.VoiceAckCloudInputT) (gen.VoiceAckCloudOutputT, error) {
		return contract.Transcode[gen.VoiceAckCloudOutputT](v.AckCloud())
	})
	contract.CallTyped(r, gen.ProcVoiceDownload, func(_ context.Context, _ contract.Caller, in gen.VoiceDownloadInputT) (gen.VoiceDownloadOutputT, error) {
		return contract.Transcode[gen.VoiceDownloadOutputT](v.Download(in.Id))
	})
	contract.CallTyped(r, gen.ProcVoiceCancel, func(_ context.Context, _ contract.Caller, in gen.VoiceCancelInputT) (gen.VoiceCancelOutputT, error) {
		return v.Cancel(in.Id), nil
	})
	contract.CallTyped(r, gen.ProcVoiceRemove, func(_ context.Context, _ contract.Caller, in gen.VoiceRemoveInputT) (gen.VoiceRemoveOutputT, error) {
		return v.Remove(in.Id), nil
	})
	// VAD：Silero 留在渲染进程 WASM，宿主只回能量检测
	contract.CallTyped(r, gen.ProcVoiceVadOpen, func(context.Context, contract.Caller, gen.VoiceVadOpenInputT) (gen.VoiceVadOpenOutputT, error) {
		return gen.VoiceVadOpenOutput{Kind: gen.VoiceVadOpenOutputKindEnergy}, nil
	})
	contract.CallTyped(r, gen.ProcVoiceVadProb, func(context.Context, contract.Caller, gen.VoiceVadProbInputT) (gen.VoiceVadProbOutputT, error) {
		return 0, nil
	})
	contract.CallTyped(r, gen.ProcVoiceVadClose, func(context.Context, contract.Caller, gen.VoiceVadCloseInputT) (gen.VoiceVadCloseOutputT, error) {
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcVoiceTranscribe, func(ctx context.Context, _ contract.Caller, in gen.VoiceTranscribeInputT) (gen.VoiceTranscribeOutputT, error) {
		if in.Wav == nil {
			return nil, bad("wav: expected Uint8Array")
		}
		wav, err := contract.DecodeBytes(in.Wav)
		if err != nil {
			return nil, err
		}
		source := "chat"
		if in.Source != nil {
			source = *in.Source
		}
		purpose := ""
		if in.Purpose != nil {
			purpose = *in.Purpose
		}
		if purpose != "" && purpose != "command" && purpose != "wake" {
			return nil, bad("purpose: invalid enum value")
		}
		return json.Marshal(v.TranscribeResult(context.WithoutCancel(ctx), wav, source, purpose))
	})
	contract.CallTyped(r, gen.ProcVoiceActivity, func(_ context.Context, _ contract.Caller, in gen.VoiceActivityInputT) (gen.VoiceActivityOutputT, error) {
		return v.ReportActivity(in.Activity, in.Source), nil
	})
	contract.CallTyped(r, gen.ProcVoiceSendToChat, func(_ context.Context, _ contract.Caller, in gen.VoiceSendToChatInputT) (gen.VoiceSendToChatOutputT, error) {
		v.SendToChat(util.UTF16Slice0(in.Text, 4000))
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcVoiceVolcSetKey, func(_ context.Context, _ contract.Caller, in gen.VoiceVolcSetKeyInputT) (gen.VoiceVolcSetKeyOutputT, error) {
		return contract.Transcode[gen.VoiceVolcSetKeyOutputT](v.SetVolcKey(in.Key))
	})
	contract.CallTyped(r, gen.ProcVoiceVolcClearKey, func(context.Context, contract.Caller, gen.VoiceVolcClearKeyInputT) (gen.VoiceVolcClearKeyOutputT, error) {
		return v.ClearVolcKey(), nil
	})
	contract.CallTyped(r, gen.ProcVoiceVolcTest, func(context.Context, contract.Caller, gen.VoiceVolcTestInputT) (gen.VoiceVolcTestOutputT, error) {
		return contract.Transcode[gen.VoiceVolcTestOutputT](v.VolcTest())
	})
	// 流式识别（豆包 2.0）：第一条 chunk 是启动结果，之后是这个会话的临时结果 / 错误；stop / cancel 后流结束
	streams := d.streams
	if streams == nil {
		streams = newVoiceStreams()
	}
	contract.StreamTyped(r, gen.ProcVoiceStreamStart, func(ctx context.Context, c contract.Caller, in gen.VoiceStreamStartInputT, emit func(gen.VoiceStreamStartChunkT) error) (any, error) {
		emitRaw := func(val any) error {
			b, err := json.Marshal(val)
			if err != nil {
				return err
			}
			return emit(json.RawMessage(b))
		}
		wc := streams.senderFor(c)
		res := v.StreamStart(wc, in.Source)
		if res.Get("ok") != true {
			if err := emitRaw(util.NewObj("type", "start").Assign(res)); err != nil {
				return nil, err
			}
			return nil, nil
		}
		sid := res.Get("id").(string)
		ps := newPushStream()
		streams.open(sid, wc.ID(), ps)
		ps.push(util.NewObj("type", "start", "ok", true, "id", sid))
		for {
			items, done := ps.next()
			for _, it := range items {
				if err := emitRaw(it); err != nil {
					v.StreamCancel(wc, sid)
					streams.close(sid, wc.ID())
					return nil, err
				}
			}
			if done {
				return nil, nil
			}
			select {
			case <-ps.wake:
			case <-ctx.Done():
				// 调用被取消（abort 帧、窗口断开）：撤销会话并结束流
				v.StreamCancel(wc, sid)
				streams.close(sid, wc.ID())
				return nil, ctx.Err()
			}
		}
	})
	contract.CallTyped(r, gen.ProcVoiceStreamPush, func(_ context.Context, c contract.Caller, in gen.VoiceStreamPushInputT) (gen.VoiceStreamPushOutputT, error) {
		if in.Pcm == nil {
			return false, bad("pcm: expected Uint8Array")
		}
		pcm, err := contract.DecodeBytes(in.Pcm)
		if err != nil {
			return false, err
		}
		if pcm == nil {
			pcm = []byte{}
		}
		return v.StreamPush(streams.senderFor(c), in.Id, pcm), nil
	})
	contract.CallTyped(r, gen.ProcVoiceStreamStop, func(_ context.Context, c contract.Caller, in gen.VoiceStreamStopInputT) (gen.VoiceStreamStopOutputT, error) {
		wc := streams.senderFor(c)
		defer streams.close(in.Id, wc.ID())
		return json.Marshal(v.StreamStop(wc, in.Id))
	})
	contract.CallTyped(r, gen.ProcVoiceStreamCancel, func(_ context.Context, c contract.Caller, in gen.VoiceStreamCancelInputT) (gen.VoiceStreamCancelOutputT, error) {
		wc := streams.senderFor(c)
		ok := v.StreamCancel(wc, in.Id)
		streams.close(in.Id, wc.ID())
		return ok, nil
	})
	contract.CallTyped(r, gen.ProcVoiceGetMascotSettings, func(context.Context, contract.Caller, gen.VoiceGetMascotSettingsInputT) (gen.VoiceGetMascotSettingsOutputT, error) {
		s := voice.GetMascotVoiceSettings(d.Mascot)
		if _, u := s.(util.JSUndefined); u || s == nil {
			return nil, nil
		}
		return contract.Transcode[gen.VoiceGetMascotSettingsOutputT](s)
	})
	contract.CallTyped(r, gen.ProcVoiceSaveMascotSettings, func(_ context.Context, _ contract.Caller, in gen.VoiceSaveMascotSettingsInputT) (gen.VoiceSaveMascotSettingsOutputT, error) {
		o, err := toUtilObj(in)
		if err != nil {
			return nil, err
		}
		voice.SaveMascotVoiceSettings(d.Mascot, o, d.Logf, r.Emit)
		return nil, nil
	})

	// ── 朗读 ──
	contract.CallTyped(r, gen.ProcTtsGetConfig, func(context.Context, contract.Caller, gen.TtsGetConfigInputT) (gen.TtsGetConfigOutputT, error) {
		cfg := t.GetConfig()
		if cfg == nil {
			return nil, nil
		}
		return contract.Transcode[gen.TtsGetConfigOutputT](cfg)
	})
	contract.CallTyped(r, gen.ProcTtsSaveConfig, func(_ context.Context, _ contract.Caller, in gen.TtsSaveConfigInputT) (gen.TtsSaveConfigOutputT, error) {
		parsed, err := toUtilVal(in)
		if err != nil {
			return nil, err
		}
		if _, err := t.SaveConfig(parsed); err != nil {
			return nil, err
		}
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcTtsTestConnection, func(_ context.Context, _ contract.Caller, in gen.TtsTestConnectionInputT) (gen.TtsTestConnectionOutputT, error) {
		parsed, err := toUtilVal(in)
		if err != nil {
			return gen.TtsTestConnectionOutput{}, err
		}
		return contract.Transcode[gen.TtsTestConnectionOutputT](t.TestConnection(parsed))
	})
	contract.CallTyped(r, gen.ProcTtsResetConfig, func(context.Context, contract.Caller, gen.TtsResetConfigInputT) (gen.TtsResetConfigOutputT, error) {
		return nil, t.ResetConfig()
	})
	contract.CallTyped(r, gen.ProcTtsVoices, func(context.Context, contract.Caller, gen.TtsVoicesInputT) (gen.TtsVoicesOutputT, error) {
		return contract.Transcode[gen.TtsVoicesOutputT](t.Voices())
	})
	contract.CallTyped(r, gen.ProcTtsPreview, func(_ context.Context, _ contract.Caller, in gen.TtsPreviewInputT) (gen.TtsPreviewOutputT, error) {
		return contract.Transcode[gen.TtsPreviewOutputT](t.Preview(in.Text, in.Provider, in.EdgeVoice, in.Rate))
	})
	contract.CallTyped(r, gen.ProcTtsStatus, func(context.Context, contract.Caller, gen.TtsStatusInputT) (gen.TtsStatusOutputT, error) {
		return contract.Transcode[gen.TtsStatusOutputT](t.Status())
	})
	contract.CallTyped(r, gen.ProcTtsStop, func(context.Context, contract.Caller, gen.TtsStopInputT) (gen.TtsStopOutputT, error) {
		return t.Stop(), nil
	})
	contract.CallTyped(r, gen.ProcTtsReply, func(_ context.Context, _ contract.Caller, raw gen.TtsReplyInputT) (gen.TtsReplyOutputT, error) {
		in, err := util.Parse(raw)
		if err != nil {
			return false, bad(err.Error())
		}
		if err := validReply(in); err != nil {
			return false, err
		}
		return t.Reply(in), nil
	})
	contract.CallTyped(r, gen.ProcTtsSpeak, func(_ context.Context, _ contract.Caller, in gen.TtsSpeakInputT) (gen.TtsSpeakOutputT, error) {
		return contract.Transcode[gen.TtsSpeakOutputT](t.Speak(in.Text))
	})
	contract.CallTyped(r, gen.ProcTtsHealth, func(_ context.Context, _ contract.Caller, in gen.TtsHealthInputT) (gen.TtsHealthOutputT, error) {
		return contract.Transcode[gen.TtsHealthOutputT](t.Health(in.Provider))
	})
	contract.CallTyped(r, gen.ProcTtsPromptVoice, func(context.Context, contract.Caller, gen.TtsPromptVoiceInputT) (gen.TtsPromptVoiceOutputT, error) {
		return t.PromptVoice(), nil
	})

	// ── 导航 ──
	contract.CallTyped(r, gen.ProcNavOpenVoiceSettings, func(context.Context, contract.Caller, gen.NavOpenVoiceSettingsInputT) (gen.NavOpenVoiceSettingsOutputT, error) {
		if d.OpenVoiceSettings != nil {
			d.OpenVoiceSettings()
		}
		return nil, nil
	})
}

func validReply(in any) error {
	o, ok := in.(*util.Obj)
	if !ok {
		return bad("expected object")
	}
	op, _ := o.Get("op").(string)
	switch op {
	case "say":
		if _, err := str(o, "id", true); err != nil {
			return err
		}
		_, err := str(o, "text", true)
		return err
	case "end":
		_, err := str(o, "id", true)
		return err
	case "stop":
		_, err := str(o, "id", false)
		return err
	}
	return bad("op: invalid union")
}
