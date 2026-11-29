package shellhandlers

import (
	"context"
	"encoding/json"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/appicon"
)

// InstallAppIcon：挂 appIcon.*（宿主部分）
func InstallAppIcon(r *contract.Router, svc *appicon.Service) {
	contract.CallTyped(r, gen.ProcAppIconGet, func(context.Context, contract.Caller, gen.AppIconGetInputT) (gen.AppIconGetOutputT, error) {
		return contract.Transcode[gen.AppIconGetOutputT](svc.Get())
	})
	contract.CallTypedWithRaw(r, gen.ProcAppIconSet, func(_ context.Context, _ contract.Caller, in gen.AppIconSetInputT, raw json.RawMessage) (gen.AppIconSetOutputT, error) {
		var check struct {
			Variant *string `json:"variant"`
		}
		if err := json.Unmarshal(raw, &check); err != nil || check.Variant == nil {
			return "", &contract.Error{Code: "BAD_INPUT", Message: "Invalid input"}
		}
		return svc.Set(in.Variant), nil
	})
}
