package shellhandlers

import (
	"context"
	"encoding/json"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/updates"
)

// InstallUpdates：挂 updates.*（updates.changed 由服务自己发布）
func InstallUpdates(r *contract.Router, svc func() *updates.Service, notes *updates.Notes) {
	get := func() (*updates.Service, error) {
		if s := svc(); s != nil {
			return s, nil
		}
		return nil, unavailable("updates")
	}
	runState := func(f func(*updates.Service) updates.State) (updates.State, error) {
		s, err := get()
		if err != nil {
			return updates.State{}, err
		}
		return f(s), nil
	}
	contract.CallTyped(r, gen.ProcUpdatesGet, func(context.Context, contract.Caller, gen.UpdatesGetInputT) (gen.UpdatesGetOutputT, error) {
		st, err := runState((*updates.Service).GetState)
		if err != nil {
			return gen.UpdatesGetOutputT{}, err
		}
		return contract.Transcode[gen.UpdatesGetOutputT](st)
	})
	contract.CallTyped(r, gen.ProcUpdatesCheck, func(context.Context, contract.Caller, gen.UpdatesCheckInputT) (gen.UpdatesCheckOutputT, error) {
		st, err := runState((*updates.Service).Check)
		if err != nil {
			return gen.UpdatesCheckOutputT{}, err
		}
		return contract.Transcode[gen.UpdatesCheckOutputT](st)
	})
	contract.CallTyped(r, gen.ProcUpdatesDownload, func(context.Context, contract.Caller, gen.UpdatesDownloadInputT) (gen.UpdatesDownloadOutputT, error) {
		st, err := runState((*updates.Service).Download)
		if err != nil {
			return gen.UpdatesDownloadOutputT{}, err
		}
		return contract.Transcode[gen.UpdatesDownloadOutputT](st)
	})
	contract.CallTyped(r, gen.ProcUpdatesInstall, func(context.Context, contract.Caller, gen.UpdatesInstallInputT) (gen.UpdatesInstallOutputT, error) {
		st, err := runState((*updates.Service).Install)
		if err != nil {
			return gen.UpdatesInstallOutputT{}, err
		}
		return contract.Transcode[gen.UpdatesInstallOutputT](st)
	})
	contract.CallTyped(r, gen.ProcUpdatesReleaseNotes, func(_ context.Context, _ contract.Caller, in gen.UpdatesReleaseNotesInputT) (gen.UpdatesReleaseNotesOutputT, error) {
		if in.Version != nil && len(*in.Version) > 64 {
			return gen.UpdatesReleaseNotesOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "Invalid input"}
		}
		v := ""
		if in.Version != nil {
			v = *in.Version
		}
		if notes == nil {
			return contract.Transcode[gen.UpdatesReleaseNotesOutputT](updates.NotesResult{Version: v})
		}
		return contract.Transcode[gen.UpdatesReleaseNotesOutputT](notes.Get(v))
	})
	contract.CallTypedWithRaw(r, gen.ProcUpdatesSetAutoCheck, func(_ context.Context, _ contract.Caller, in gen.UpdatesSetAutoCheckInputT, raw json.RawMessage) (gen.UpdatesSetAutoCheckOutputT, error) {
		var check map[string]json.RawMessage
		if err := json.Unmarshal(raw, &check); err != nil || check == nil {
			return gen.UpdatesSetAutoCheckOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "Invalid input"}
		}
		if _, ok := check["on"]; !ok {
			return gen.UpdatesSetAutoCheckOutputT{}, &contract.Error{Code: "BAD_INPUT", Message: "Invalid input"}
		}
		s, err := get()
		if err != nil {
			return gen.UpdatesSetAutoCheckOutputT{}, err
		}
		s.SetAutoCheck(in.On)
		return contract.Transcode[gen.UpdatesSetAutoCheckOutputT](s.GetState())
	})
}
