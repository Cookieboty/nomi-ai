package shellhandlers

// gateway.*：契约 shell 域的网关部分（GatewayService）。
// gateway.detect = gwstore.Service.Detect；gateway.terminal* = TerminalCommands（InstallTerminal）。

import (
	"context"
	"encoding/json"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/gwstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/terminal"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/models"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func parseObj(raw json.RawMessage) (*u.Obj, error) {
	if len(raw) == 0 {
		return u.NewObj(), nil
	}
	v, err := u.Parse(raw)
	if err != nil {
		return nil, &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
	}
	o, _ := v.(*u.Obj)
	if o == nil {
		o = u.NewObj()
	}
	return o, nil
}

func toObj(v any) (*u.Obj, error) {
	b, err := json.Marshal(v)
	if err != nil {
		return nil, badInput(err)
	}
	return parseObj(b)
}

func gwNeed(svc *gwstore.Service) (*gwstore.Service, error) {
	if svc == nil {
		return nil, &contract.Error{Code: "UNAVAILABLE", Message: "Service 'gateway' is not available"}
	}
	return svc, nil
}

func gwOut[Out any](v any, err error) (Out, error) {
	var zero Out
	if err != nil {
		return zero, err
	}
	return contract.Transcode[Out](v)
}

// GatewayProcedures：本文件注册的过程（测试 / 文档用）
var GatewayProcedures = []string{
	"gateway.state", "gateway.catalogModels", "gateway.nomiContext", "gateway.detect", "gateway.retry", "gateway.upsertProvider", "gateway.removeProvider", "gateway.reorderProviders", "gateway.setProviderEnabled",
	"gateway.setAssignment", "gateway.setOptions", "gateway.resetToken", "gateway.clearLearned",
	"gateway.confirmPrivateHost", "gateway.privacyPreview", "gateway.privacyLog", "gateway.privacyClearLog",
	"gateway.privacyAddAllow", "gateway.privacyRemoveAllow", "gateway.privacyAddSecret",
	"gateway.privacyRemoveSecret", "gateway.privacySetAction",
	"gateway.terminalState", "gateway.terminalSet",
}

// InstallGateway：注册 gateway.*（gateway.changed 由服务的 Broadcast 发出）。svc 为 nil 时 UNAVAILABLE。
func InstallGateway(r *contract.Router, svc *gwstore.Service) {
	contract.CallTyped(r, gen.ProcGatewayState, func(context.Context, contract.Caller, gen.GatewayStateInputT) (gen.GatewayStateOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return gen.GatewayStateOutputT{}, err
		}
		out, err := contract.Transcode[gen.GatewayStateOutputT](g.State())
		if err != nil {
			return gen.GatewayStateOutputT{}, err
		}
		out.Providers = contract.NonNilSlice(out.Providers)
		out.AllowedPrivateHosts = contract.NonNilSlice(out.AllowedPrivateHosts)
		return out, nil
	})
	// 内置模型目录（不依赖网关服务）：第三方模型「按哪个已知模型处理」的选择列表
	contract.CallTyped(r, gen.ProcGatewayCatalogModels, func(context.Context, contract.Caller, gen.GatewayCatalogModelsInputT) (gen.GatewayCatalogModelsOutputT, error) {
		out, err := contract.Transcode[gen.GatewayCatalogModelsOutputT](models.CatalogModels())
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	})
	// 网关服务还没起来时当作没配模型（视图按默认预算）
	contract.CallTyped(r, gen.ProcGatewayNomiContext, func(_ context.Context, _ contract.Caller, in gen.GatewayNomiContextInputT) (gen.GatewayNomiContextOutputT, error) {
		if svc == nil {
			return nil, nil
		}
		role := strVal(in.Role)
		if role == "" {
			role = "chat"
		}
		var tokPtr *float64
		if in.ContextTokens != nil && *in.ContextTokens > 0 {
			f := float64(*in.ContextTokens)
			tokPtr = &f
		}
		if o := svc.NomiContextWithTokens(role, in.LongContext, tokPtr); o != nil {
			return contract.Transcode[gen.GatewayNomiContextOutputT](o)
		}
		return nil, nil
	})
	contract.CallTypedWithRaw(r, gen.ProcGatewayDetect, func(_ context.Context, _ contract.Caller, _ gen.GatewayDetectInputT, raw json.RawMessage) (gen.GatewayDetectOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return gen.GatewayDetectOutputT{}, err
		}
		inObj, err := parseObj(raw)
		if err != nil {
			return gen.GatewayDetectOutputT{}, err
		}
		out, err := gwOut[gen.GatewayDetectOutputT](g.Detect(inObj))
		if err != nil {
			return gen.GatewayDetectOutputT{}, err
		}
		out.Models = contract.NonNilSlice(out.Models)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcGatewayRetry, func(context.Context, contract.Caller, gen.GatewayRetryInputT) (gen.GatewayRetryOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return nil, err
		}
		g.Retry()
		return nil, nil
	})
	contract.CallTypedWithRaw(r, gen.ProcGatewayUpsertProvider, func(_ context.Context, _ contract.Caller, _ gen.GatewayUpsertProviderInputT, raw json.RawMessage) (gen.GatewayUpsertProviderOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return gen.GatewayUpsertProviderOutputT{}, err
		}
		inObj, err := parseObj(raw)
		if err != nil {
			return gen.GatewayUpsertProviderOutputT{}, err
		}
		out, err := gwOut[gen.GatewayUpsertProviderOutputT](g.UpsertProvider(inObj))
		if err != nil {
			return gen.GatewayUpsertProviderOutputT{}, err
		}
		out.Keys = contract.NonNilSlice(out.Keys)
		out.Models = contract.NonNilSlice(out.Models)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcGatewayRemoveProvider, func(_ context.Context, _ contract.Caller, in gen.GatewayRemoveProviderInputT) (gen.GatewayRemoveProviderOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return nil, err
		}
		return nil, g.RemoveProvider(in.Id)
	})
	contract.CallTyped(r, gen.ProcGatewaySetProviderEnabled, func(_ context.Context, _ contract.Caller, in gen.GatewaySetProviderEnabledInputT) (gen.GatewaySetProviderEnabledOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return nil, err
		}
		return nil, g.SetProviderEnabled(in.Id, in.Enabled)
	})
	contract.CallTyped(r, gen.ProcGatewayReorderProviders, func(_ context.Context, _ contract.Caller, in gen.GatewayReorderProvidersInputT) (gen.GatewayReorderProvidersOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return nil, err
		}
		return nil, g.ReorderProviders(contract.NonNilSlice(in.Ids))
	})
	contract.CallTypedWithRaw(r, gen.ProcGatewaySetAssignment, func(_ context.Context, _ contract.Caller, in gen.GatewaySetAssignmentInputT, raw json.RawMessage) (gen.GatewaySetAssignmentOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return nil, err
		}
		inObj, err := parseObj(raw)
		if err != nil {
			return nil, err
		}
		p, _ := inObj.Get("patch").(*u.Obj)
		return nil, g.SetAssignmentFor(in.Client, p)
	})
	contract.CallTypedWithRaw(r, gen.ProcGatewaySetOptions, func(_ context.Context, _ contract.Caller, _ gen.GatewaySetOptionsInputT, raw json.RawMessage) (gen.GatewaySetOptionsOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return gen.GatewaySetOptionsOutputT{}, err
		}
		inObj, err := parseObj(raw)
		if err != nil {
			return gen.GatewaySetOptionsOutputT{}, err
		}
		out, err := gwOut[gen.GatewaySetOptionsOutputT](g.SetOptions(inObj))
		if err != nil {
			return gen.GatewaySetOptionsOutputT{}, err
		}
		out.Providers = contract.NonNilSlice(out.Providers)
		out.AllowedPrivateHosts = contract.NonNilSlice(out.AllowedPrivateHosts)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcGatewayResetToken, func(_ context.Context, _ contract.Caller, in gen.GatewayResetTokenInputT) (gen.GatewayResetTokenOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return nil, err
		}
		return nil, g.ResetTokenFor(in.Client)
	})
	contract.CallTyped(r, gen.ProcGatewayClearLearned, func(_ context.Context, _ contract.Caller, in gen.GatewayClearLearnedInputT) (gen.GatewayClearLearnedOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return nil, err
		}
		return nil, g.ClearLearned(in.ProviderId)
	})
	contract.CallTyped(r, gen.ProcGatewayConfirmPrivateHost, func(_ context.Context, _ contract.Caller, in gen.GatewayConfirmPrivateHostInputT) (gen.GatewayConfirmPrivateHostOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return nil, err
		}
		return nil, g.ConfirmPrivateHost(in.HostPort)
	})
	contract.CallTyped(r, gen.ProcGatewayPrivacyPreview, func(_ context.Context, _ contract.Caller, in gen.GatewayPrivacyPreviewInputT) (gen.GatewayPrivacyPreviewOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return gen.GatewayPrivacyPreviewOutputT{}, err
		}
		out, err := contract.Transcode[gen.GatewayPrivacyPreviewOutputT](g.PreviewPrivacy(in.Text))
		if err != nil {
			return gen.GatewayPrivacyPreviewOutputT{}, err
		}
		out.Hits = contract.NonNilSlice(out.Hits)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcGatewayPrivacyLog, func(context.Context, contract.Caller, gen.GatewayPrivacyLogInputT) (gen.GatewayPrivacyLogOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return nil, err
		}
		out, err := contract.Transcode[gen.GatewayPrivacyLogOutputT](g.PrivacyLogEntries())
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	})
	contract.CallTyped(r, gen.ProcGatewayPrivacyClearLog, func(context.Context, contract.Caller, gen.GatewayPrivacyClearLogInputT) (gen.GatewayPrivacyClearLogOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return nil, err
		}
		g.ClearPrivacyLog()
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcGatewayPrivacyAddAllow, func(_ context.Context, _ contract.Caller, in gen.GatewayPrivacyAddAllowInputT) (gen.GatewayPrivacyAddAllowOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return gen.GatewayPrivacyAddAllowOutputT{}, err
		}
		inObj, err := parseObj(in)
		if err != nil {
			return gen.GatewayPrivacyAddAllowOutputT{}, err
		}
		out, err := gwOut[gen.GatewayPrivacyAddAllowOutputT](g.AddPrivacyAllow(inObj))
		if err != nil {
			return gen.GatewayPrivacyAddAllowOutputT{}, err
		}
		out.Providers = contract.NonNilSlice(out.Providers)
		out.AllowedPrivateHosts = contract.NonNilSlice(out.AllowedPrivateHosts)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcGatewayPrivacyRemoveAllow, func(_ context.Context, _ contract.Caller, in gen.GatewayPrivacyRemoveAllowInputT) (gen.GatewayPrivacyRemoveAllowOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return gen.GatewayPrivacyRemoveAllowOutputT{}, err
		}
		out, err := gwOut[gen.GatewayPrivacyRemoveAllowOutputT](g.RemovePrivacyAllow(in.Tag))
		if err != nil {
			return gen.GatewayPrivacyRemoveAllowOutputT{}, err
		}
		out.Providers = contract.NonNilSlice(out.Providers)
		out.AllowedPrivateHosts = contract.NonNilSlice(out.AllowedPrivateHosts)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcGatewayPrivacyAddSecret, func(_ context.Context, _ contract.Caller, in gen.GatewayPrivacyAddSecretInputT) (gen.GatewayPrivacyAddSecretOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return gen.GatewayPrivacyAddSecretOutputT{}, err
		}
		inObj, err := toObj(in)
		if err != nil {
			return gen.GatewayPrivacyAddSecretOutputT{}, err
		}
		out, err := gwOut[gen.GatewayPrivacyAddSecretOutputT](g.AddPrivacySecret(inObj))
		if err != nil {
			return gen.GatewayPrivacyAddSecretOutputT{}, err
		}
		out.Providers = contract.NonNilSlice(out.Providers)
		out.AllowedPrivateHosts = contract.NonNilSlice(out.AllowedPrivateHosts)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcGatewayPrivacyRemoveSecret, func(_ context.Context, _ contract.Caller, in gen.GatewayPrivacyRemoveSecretInputT) (gen.GatewayPrivacyRemoveSecretOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return gen.GatewayPrivacyRemoveSecretOutputT{}, err
		}
		out, err := gwOut[gen.GatewayPrivacyRemoveSecretOutputT](g.RemovePrivacySecret(in.Id))
		if err != nil {
			return gen.GatewayPrivacyRemoveSecretOutputT{}, err
		}
		out.Providers = contract.NonNilSlice(out.Providers)
		out.AllowedPrivateHosts = contract.NonNilSlice(out.AllowedPrivateHosts)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcGatewayPrivacySetAction, func(_ context.Context, _ contract.Caller, in gen.GatewayPrivacySetActionInputT) (gen.GatewayPrivacySetActionOutputT, error) {
		g, err := gwNeed(svc)
		if err != nil {
			return gen.GatewayPrivacySetActionOutputT{}, err
		}
		out, err := gwOut[gen.GatewayPrivacySetActionOutputT](g.SetPrivacyAction(in.Kind, in.Action))
		if err != nil {
			return gen.GatewayPrivacySetActionOutputT{}, err
		}
		out.Providers = contract.NonNilSlice(out.Providers)
		out.AllowedPrivateHosts = contract.NonNilSlice(out.AllowedPrivateHosts)
		return out, nil
	})
}

// InstallTerminal：gateway.terminalState / gateway.terminalSet（= need(s.terminal, 'terminal')）
func InstallTerminal(r *contract.Router, t *terminal.Commands) {
	need := func() (*terminal.Commands, error) {
		if t == nil {
			return nil, &contract.Error{Code: "UNAVAILABLE", Message: "Service 'terminal' is not available"}
		}
		return t, nil
	}
	contract.CallTyped(r, gen.ProcGatewayTerminalState, func(context.Context, contract.Caller, gen.GatewayTerminalStateInputT) (gen.GatewayTerminalStateOutputT, error) {
		cmd, err := need()
		if err != nil {
			return gen.GatewayTerminalStateOutputT{}, err
		}
		out, err := contract.Transcode[gen.GatewayTerminalStateOutputT](cmd.State())
		if err != nil {
			return gen.GatewayTerminalStateOutputT{}, err
		}
		out.RcFiles = contract.NonNilSlice(out.RcFiles)
		out.Commands = contract.NonNilSlice(out.Commands)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcGatewayTerminalSet, func(_ context.Context, _ contract.Caller, in gen.GatewayTerminalSetInputT) (gen.GatewayTerminalSetOutputT, error) {
		cmd, err := need()
		if err != nil {
			return gen.GatewayTerminalSetOutputT{}, err
		}
		out, err := gwOut[gen.GatewayTerminalSetOutputT](cmd.Set(in.Enabled, in.AddToPath))
		if err != nil {
			return gen.GatewayTerminalSetOutputT{}, err
		}
		out.RcFiles = contract.NonNilSlice(out.RcFiles)
		out.Commands = contract.NonNilSlice(out.Commands)
		return out, nil
	})
}
