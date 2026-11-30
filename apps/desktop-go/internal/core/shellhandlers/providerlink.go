package shellhandlers

// providerLink.*：契约 shell 域的 providerLink 部分
// （第三方供应商链接，docs/integrations/provider-link.md）。providerLink.changed 由服务的 Publish 发出。

import (
	"context"
	"errors"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/providerlink"
)

// ProviderLinkProcedures：本文件注册的过程
var ProviderLinkProcedures = []string{
	"providerLink.list", "providerLink.accept", "providerLink.reject", "providerLink.connect",
}

// linkErr：链接 / 授权失败 → 契约错误 PROVIDER_LINK_FAILED（message 是错误码，视图翻译）
func linkErr(err error) error {
	var e *providerlink.Error
	if errors.As(err, &e) {
		return &contract.Error{Code: "PROVIDER_LINK_FAILED", Message: e.Code}
	}
	return err
}

// InstallProviderLink：svc 为 nil 时 UNAVAILABLE
func InstallProviderLink(r *contract.Router, svc *providerlink.Service) {
	need := func() (*providerlink.Service, error) {
		if svc == nil {
			return nil, &contract.Error{Code: "UNAVAILABLE", Message: "Service 'providerLink' is not available"}
		}
		return svc, nil
	}
	contract.CallTyped(r, gen.ProcProviderLinkList, func(context.Context, contract.Caller, gen.ProviderLinkListInputT) (gen.ProviderLinkListOutputT, error) {
		s, err := need()
		if err != nil {
			return nil, err
		}
		out, err := contract.Transcode[gen.ProviderLinkListOutputT](s.List())
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	})
	contract.CallTyped(r, gen.ProcProviderLinkAccept, func(_ context.Context, _ contract.Caller, in gen.ProviderLinkAcceptInputT) (gen.ProviderLinkAcceptOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.ProviderLinkAcceptOutputT{}, err
		}
		res, err := s.Accept(in.Id)
		if err != nil {
			return gen.ProviderLinkAcceptOutputT{}, linkErr(err)
		}
		return contract.Transcode[gen.ProviderLinkAcceptOutputT](res)
	})
	contract.CallTyped(r, gen.ProcProviderLinkReject, func(_ context.Context, _ contract.Caller, in gen.ProviderLinkRejectInputT) (gen.ProviderLinkRejectOutputT, error) {
		s, err := need()
		if err != nil {
			return nil, err
		}
		s.Reject(in.Id)
		return nil, nil
	})
	contract.CallTyped(r, gen.ProcProviderLinkConnect, func(_ context.Context, _ contract.Caller, in gen.ProviderLinkConnectInputT) (gen.ProviderLinkConnectOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.ProviderLinkConnectOutputT{}, err
		}
		res, err := s.Connect(in.Issuer)
		if err != nil {
			return gen.ProviderLinkConnectOutputT{}, linkErr(err)
		}
		return contract.Transcode[gen.ProviderLinkConnectOutputT](res)
	})
}
