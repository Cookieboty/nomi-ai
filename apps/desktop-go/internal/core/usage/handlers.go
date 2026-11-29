package usage

import (
	"context"
	"encoding/json"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

var errBadInput = &contract.Error{Code: "BAD_INPUT", Message: "Invalid input"}

func parseInput(raw json.RawMessage) (*u.Obj, bool) {
	if len(raw) == 0 {
		return nil, false
	}
	v, err := u.Parse(raw)
	if err != nil {
		return nil, false
	}
	o, ok := v.(*u.Obj)
	return o, ok
}

func present(o *u.Obj, k string) bool { return o.Has(k) && o.Get(k) != u.Undefined }

// detailInput：zod UsageDetailQuery（未知字段剥掉）
func detailInput(o *u.Obj) (*u.Obj, bool) {
	out := u.NewObj()
	for _, k := range []string{"from", "to", "source", "model", "session", "sort", "dir", "limit", "offset"} {
		if !present(o, k) {
			continue
		}
		v := o.Get(k)
		switch k {
		case "from", "to", "limit", "offset":
			if _, ok := v.(float64); !ok {
				return nil, false
			}
		case "sort":
			if v != "ts" && v != "tokens" && v != "cost" && v != "model" && v != "source" {
				return nil, false
			}
		case "dir":
			if v != "asc" && v != "desc" {
				return nil, false
			}
		default:
			if _, ok := v.(string); !ok {
				return nil, false
			}
		}
		out.Set(k, v)
	}
	return out, true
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
	return func(_ context.Context, _ contract.Caller, _ In) (Out, error) {
		var zero Out
		s, err := getUsageSvc(svc)
		if err != nil {
			return zero, err
		}
		v, err := f(s)
		if err != nil {
			return zero, err
		}
		return contract.Transcode[Out](v)
	}
}

func usageCallWithRaw[In, Out any](svc func() *UsageService, f func(s *UsageService, raw json.RawMessage) (any, error)) func(context.Context, contract.Caller, In, json.RawMessage) (Out, error) {
	return func(_ context.Context, _ contract.Caller, _ In, raw json.RawMessage) (Out, error) {
		var zero Out
		s, err := getUsageSvc(svc)
		if err != nil {
			return zero, err
		}
		v, err := f(s, raw)
		if err != nil {
			return zero, err
		}
		return contract.Transcode[Out](v)
	}
}

// Install：挂 usage.*（usage.changed 由服务发布）。svc 返回 nil = 服务未就绪。
func Install(r *contract.Router, svc func() *UsageService) {
	contract.CallTyped(r, gen.ProcUsageState, usageCall[gen.UsageStateInputT, gen.UsageStateOutputT](svc, func(s *UsageService) (any, error) {
		return jsrt.Block(jsrt.Call(s.ReadState))
	}))
	contract.CallTypedWithRaw(r, gen.ProcUsageSetSettings, usageCallWithRaw[gen.UsageSetSettingsInputT, gen.UsageSetSettingsOutputT](svc, func(s *UsageService, raw json.RawMessage) (any, error) {
		o, ok := parseInput(raw)
		if !ok {
			return nil, errBadInput
		}
		var st UsageSettings
		var err error
		jsrt.Run(func() { st, err = s.SetSettings(o) })
		if err != nil {
			return nil, err
		}
		return st.ToObj(), nil
	}))
	contract.CallTypedWithRaw(r, gen.ProcUsageQuery, usageCallWithRaw[gen.UsageQueryInputT, gen.UsageQueryOutputT](svc, func(s *UsageService, raw json.RawMessage) (any, error) {
		o, ok := parseInput(raw)
		if !ok {
			return nil, errBadInput
		}
		rg := o.Get("range")
		if rg != "today" && rg != "7d" && rg != "30d" && rg != "90d" {
			return nil, errBadInput
		}
		return jsrt.Block(jsrt.Call(func() *jsrt.Promise[*u.Obj] { return s.ReadQuery(rg) }))
	}))
	contract.CallTypedWithRaw(r, gen.ProcUsageDetails, usageCallWithRaw[gen.UsageDetailsInputT, gen.UsageDetailsOutputT](svc, func(s *UsageService, raw json.RawMessage) (any, error) {
		o, ok := parseInput(raw)
		if ok {
			o, ok = detailInput(o)
		}
		if !ok {
			return nil, errBadInput
		}
		return jsrt.Block(jsrt.Call(func() *jsrt.Promise[DetailResult] { return s.ReadDetails(o) }))
	}))
	contract.CallTyped(r, gen.ProcUsageHeatmap, usageCall[gen.UsageHeatmapInputT, gen.UsageHeatmapOutputT](svc, func(s *UsageService) (any, error) {
		return jsrt.Block(jsrt.Call(s.ReadHeatmap))
	}))
	contract.CallTypedWithRaw(r, gen.ProcUsageCsv, usageCallWithRaw[gen.UsageCsvInputT, gen.UsageCsvOutputT](svc, func(s *UsageService, raw json.RawMessage) (any, error) {
		o, ok := parseInput(raw)
		if ok {
			o, ok = detailInput(o)
		}
		if !ok {
			return nil, errBadInput
		}
		return jsrt.Block(jsrt.Call(func() *jsrt.Promise[string] { return s.ReadCsv(o) }))
	}))
	contract.CallTyped(r, gen.ProcUsageClear, usageCall[gen.UsageClearInputT, gen.UsageClearOutputT](svc, func(s *UsageService) (any, error) {
		var st *u.Obj
		var err error
		jsrt.Run(func() { st, err = s.ClearWithState() })
		if err != nil {
			return nil, err
		}
		return st, nil
	}))
	contract.CallTyped(r, gen.ProcUsageScan, usageCall[gen.UsageScanInputT, gen.UsageScanOutputT](svc, func(s *UsageService) (any, error) {
		return jsrt.Block(jsrt.Call(s.ScanWithState))
	}))
	contract.CallTypedWithRaw(r, gen.ProcUsageEndpoint, usageCallWithRaw[gen.UsageEndpointInputT, gen.UsageEndpointOutputT](svc, func(s *UsageService, raw json.RawMessage) (any, error) {
		o, ok := parseInput(raw)
		if !ok {
			return nil, errBadInput
		}
		src, ok := o.Get("source").(string)
		if !ok {
			return nil, errBadInput
		}
		return jsrt.Block(jsrt.Call(func() *jsrt.Promise[*u.Obj] { return s.ReadEndpoint(src) }))
	}))
	contract.CallTyped(r, gen.ProcUsagePriceSync, usageCall[gen.UsagePriceSyncInputT, gen.UsagePriceSyncOutputT](svc, func(s *UsageService) (any, error) {
		return jsrt.Block(jsrt.Call(s.SyncPrices))
	}))
	contract.CallTyped(r, gen.ProcUsageQuota, func(_ context.Context, _ contract.Caller, _ gen.UsageQuotaInputT) (gen.UsageQuotaOutputT, error) {
		s, err := getUsageSvc(svc)
		if err != nil {
			return nil, err
		}
		es, err := jsrt.Block(jsrt.Call(s.QuotaViewed))
		if err != nil {
			return nil, err
		}
		out, err := contract.Transcode[gen.UsageQuotaOutputT](entriesObj(es))
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	})
	contract.CallTypedWithRaw(r, gen.ProcUsageQuotaRefresh, usageCallWithRaw[gen.UsageQuotaRefreshInputT, gen.UsageQuotaRefreshOutputT](svc, func(s *UsageService, raw json.RawMessage) (any, error) {
		o, ok := parseInput(raw)
		if !ok {
			return nil, errBadInput
		}
		tool := ""
		if present(o, "tool") {
			if tool = QuotaToolOf(o.Get("tool")); tool == "" {
				return nil, errBadInput
			}
		}
		rep, err := jsrt.Block(jsrt.Call(func() *jsrt.Promise[QuotaRefreshReport] { return s.RefreshQuota(tool) }))
		if err != nil {
			return nil, err
		}
		return rep.ToObj(), nil
	}))
	contract.CallTyped(r, gen.ProcUsageQuotaHook, usageCall[gen.UsageQuotaHookInputT, gen.UsageQuotaHookOutputT](svc, func(s *UsageService) (any, error) {
		return jsrt.Call(s.QuotaHookStatus).ToObj(), nil
	}))
	contract.CallTypedWithRaw(r, gen.ProcUsageQuotaHookSet, usageCallWithRaw[gen.UsageQuotaHookSetInputT, gen.UsageQuotaHookSetOutputT](svc, func(s *UsageService, raw json.RawMessage) (any, error) {
		o, ok := parseInput(raw)
		if !ok {
			return nil, errBadInput
		}
		en, ok := o.Get("enabled").(bool)
		if !ok {
			return nil, errBadInput
		}
		var st HookStatus
		var err error
		jsrt.Run(func() { st, err = s.SetQuotaHook(en) })
		if err != nil {
			return nil, err
		}
		return st.ToObj(), nil
	}))
}
