package shellhandlers

import (
	"context"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/app/diagnostics"
)

func unavailable(svc string) error {
	return &contract.Error{Code: "UNAVAILABLE", Message: "Service '" + svc + "' is not available"}
}

func badInput(err error) error { return &contract.Error{Code: "BAD_INPUT", Message: err.Error()} }

// InstallDiagnostics：挂 diagnostics.*
func InstallDiagnostics(r *contract.Router, svc func() *diagnostics.Service) {
	need := func() (*diagnostics.Service, error) {
		if s := svc(); s != nil {
			return s, nil
		}
		return nil, unavailable("diagnostics")
	}
	contract.CallTyped(r, gen.ProcDiagnosticsGet, func(context.Context, contract.Caller, gen.DiagnosticsGetInputT) (gen.DiagnosticsGetOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.DiagnosticsGetOutputT{}, err
		}
		return contract.Transcode[gen.DiagnosticsGetOutputT](s.View())
	})
	contract.CallTyped(r, gen.ProcDiagnosticsSet, func(_ context.Context, _ contract.Caller, in gen.DiagnosticsSetInputT) (gen.DiagnosticsSetOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.DiagnosticsSetOutputT{}, err
		}
		return contract.Transcode[gen.DiagnosticsSetOutputT](s.Set(in.On))
	})
	contract.CallTyped(r, gen.ProcDiagnosticsOpenFolder, func(context.Context, contract.Caller, gen.DiagnosticsOpenFolderInputT) (gen.DiagnosticsOpenFolderOutputT, error) {
		s, err := need()
		if err != nil {
			return false, err
		}
		return s.OpenLogFolder()
	})
	contract.CallTyped(r, gen.ProcDiagnosticsExport, func(context.Context, contract.Caller, gen.DiagnosticsExportInputT) (gen.DiagnosticsExportOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.DiagnosticsExportOutputT{}, err
		}
		return contract.Transcode[gen.DiagnosticsExportOutputT](s.ExportBundle())
	})
	contract.CallTyped(r, gen.ProcDiagnosticsCliRecords, func(_ context.Context, _ contract.Caller, in gen.DiagnosticsCliRecordsInputT) (gen.DiagnosticsCliRecordsOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.DiagnosticsCliRecordsOutputT{}, err
		}
		out, err := contract.Transcode[gen.DiagnosticsCliRecordsOutputT](s.CliRecords(diagnostics.CliRecordsQuery{
			TabID: in.TabId,
			From:  in.From,
			To:    in.To,
		}))
		if err != nil {
			return gen.DiagnosticsCliRecordsOutputT{}, err
		}
		out.Records = contract.NonNilSlice(out.Records)
		return out, nil
	})
	contract.CallTyped(r, gen.ProcDiagnosticsGatewayTrace, func(_ context.Context, _ contract.Caller, in gen.DiagnosticsGatewayTraceInputT) (gen.DiagnosticsGatewayTraceOutputT, error) {
		s, err := need()
		if err != nil {
			return gen.DiagnosticsGatewayTraceOutputT{}, err
		}
		return contract.Transcode[gen.DiagnosticsGatewayTraceOutputT](s.GatewayTrace(in.TraceId))
	})
}
