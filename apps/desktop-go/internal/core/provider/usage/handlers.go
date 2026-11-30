package usage

import (
	"context"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
)

var errBadInput = &contract.Error{Code: "BAD_INPUT", Message: "Invalid input"}

func validDetailQueryInput(in DetailQueryInput) bool {
	if in.Sort != nil {
		switch *in.Sort {
		case gen.UsageDetailsInputSortTs, gen.UsageDetailsInputSortTokens, gen.UsageDetailsInputSortCost,
			gen.UsageDetailsInputSortModel, gen.UsageDetailsInputSortSource:
		default:
			return false
		}
	}
	if in.Dir != nil && *in.Dir != gen.UsageDetailsInputDirAsc && *in.Dir != gen.UsageDetailsInputDirDesc {
		return false
	}
	return true
}

func entriesObj(es []QuotaEntry) []any {
	out := make([]any, len(es))
	for i, e := range es {
		out[i] = e.ToObj()
	}
	return out
}

func getUsageSvc(svc func() *UsageService) (*UsageService, error) {
	if s := svc(); s != nil {
		return s, nil
	}
	return nil, &contract.Error{Code: "UNAVAILABLE", Message: "Service 'usage' is not available"}
}

func usageCall[In, Out any](svc func() *UsageService, f func(s *UsageService) (any, error)) func(context.Context, contract.Caller, In) (Out, error) {
	return usageCallIn[In, Out](svc, func(s *UsageService, _ In) (any, error) {
		return f(s)
	})
}

func usageCallIn[In, Out any](svc func() *UsageService, f func(s *UsageService, in In) (any, error)) func(context.Context, contract.Caller, In) (Out, error) {
	return func(_ context.Context, _ contract.Caller, in In) (Out, error) {
		var zero Out
		s, err := getUsageSvc(svc)
		if err != nil {
			return zero, err
		}
		v, err := f(s, in)
		if err != nil {
			return zero, err
		}
		return contract.Transcode[Out](v)
	}
}

// Install：挂 usage.*（usage.changed 由服务发布）。svc 返回 nil = 服务未就绪。
func Install(r *contract.Router, svc func() *UsageService) {
	contract.CallTyped(r, gen.ProcUsageState, usageCall[gen.UsageStateInputT, gen.UsageStateOutputT](svc, func(s *UsageService) (any, error) {
		return s.ReadState()
	}))
	contract.CallTyped(r, gen.ProcUsageSetSettings, usageCallIn[gen.UsageSetSettingsInputT, gen.UsageSetSettingsOutputT](svc, func(s *UsageService, in gen.UsageSetSettingsInputT) (any, error) {
		m, ok := in.(map[string]any)
		if !ok || m == nil {
			return nil, errBadInput
		}
		st, err := s.SetSettings(UsageSettingsPatchFromMap(m))
		if err != nil {
			return nil, err
		}
		return st.ToObj(), nil
	}))
	contract.CallTyped(r, gen.ProcUsageQuery, usageCallIn[gen.UsageQueryInputT, gen.UsageQueryOutputT](svc, func(s *UsageService, in gen.UsageQueryInputT) (any, error) {
		switch in.Range {
		case gen.UsageQueryInputRangeToday, gen.UsageQueryInputRange7d, gen.UsageQueryInputRange30d, gen.UsageQueryInputRange90d:
		default:
			return nil, errBadInput
		}
		return s.ReadQuery(in.Range)
	}))
	contract.CallTyped(r, gen.ProcUsageDetails, usageCallIn[gen.UsageDetailsInputT, gen.UsageDetailsOutputT](svc, func(s *UsageService, in gen.UsageDetailsInputT) (any, error) {
		dq := DetailQueryInput(in)
		if !validDetailQueryInput(dq) {
			return nil, errBadInput
		}
		return s.ReadDetails(s.BuildDetailQuery(dq))
	}))
	contract.CallTyped(r, gen.ProcUsageHeatmap, usageCall[gen.UsageHeatmapInputT, gen.UsageHeatmapOutputT](svc, func(s *UsageService) (any, error) {
		return s.ReadHeatmap()
	}))
	contract.CallTyped(r, gen.ProcUsageCsv, usageCallIn[gen.UsageCsvInputT, gen.UsageCsvOutputT](svc, func(s *UsageService, in gen.UsageCsvInputT) (any, error) {
		dq := DetailQueryInput(in)
		if !validDetailQueryInput(dq) {
			return nil, errBadInput
		}
		return s.ReadCsv(s.BuildDetailQuery(dq))
	}))
	contract.CallTyped(r, gen.ProcUsageClear, usageCall[gen.UsageClearInputT, gen.UsageClearOutputT](svc, func(s *UsageService) (any, error) {
		return s.ClearWithState()
	}))
	contract.CallTyped(r, gen.ProcUsageScan, usageCall[gen.UsageScanInputT, gen.UsageScanOutputT](svc, func(s *UsageService) (any, error) {
		return s.ScanWithState()
	}))
	contract.CallTyped(r, gen.ProcUsageEndpoint, usageCallIn[gen.UsageEndpointInputT, gen.UsageEndpointOutputT](svc, func(s *UsageService, in gen.UsageEndpointInputT) (any, error) {
		return s.ReadEndpoint(in.Source)
	}))
	contract.CallTyped(r, gen.ProcUsagePriceSync, usageCall[gen.UsagePriceSyncInputT, gen.UsagePriceSyncOutputT](svc, func(s *UsageService) (any, error) {
		return s.SyncPrices()
	}))
	contract.CallTyped(r, gen.ProcUsageQuota, func(_ context.Context, _ contract.Caller, _ gen.UsageQuotaInputT) (gen.UsageQuotaOutputT, error) {
		s, err := getUsageSvc(svc)
		if err != nil {
			return nil, err
		}
		es, err := s.QuotaViewed()
		if err != nil {
			return nil, err
		}
		out, err := contract.Transcode[gen.UsageQuotaOutputT](entriesObj(es))
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	})
	contract.CallTyped(r, gen.ProcUsageQuotaRefresh, usageCallIn[gen.UsageQuotaRefreshInputT, gen.UsageQuotaRefreshOutputT](svc, func(s *UsageService, in gen.UsageQuotaRefreshInputT) (any, error) {
		tool := ""
		if in.Tool != nil {
			if tool = QuotaToolOf(*in.Tool); tool == "" {
				return nil, errBadInput
			}
		}
		rep, err := s.RefreshQuota(tool)
		if err != nil {
			return nil, err
		}
		return rep.ToObj(), nil
	}))
	contract.CallTyped(r, gen.ProcUsageQuotaHook, usageCall[gen.UsageQuotaHookInputT, gen.UsageQuotaHookOutputT](svc, func(s *UsageService) (any, error) {
		return s.QuotaHookStatus().ToObj(), nil
	}))
	contract.CallTyped(r, gen.ProcUsageQuotaHookSet, usageCallIn[gen.UsageQuotaHookSetInputT, gen.UsageQuotaHookSetOutputT](svc, func(s *UsageService, in gen.UsageQuotaHookSetInputT) (any, error) {
		st, err := s.SetQuotaHook(in.Enabled)
		if err != nil {
			return nil, err
		}
		return st.ToObj(), nil
	}))
}
