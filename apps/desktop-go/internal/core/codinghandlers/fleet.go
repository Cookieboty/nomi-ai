package codinghandlers

// fleet.*：Agent 看板（core/fleet）。不进 GIL：服务自己在 GIL 外读任务与进程表，只在读标签时进 GIL。

import (
	"errors"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/fleet"
)

// Fleet = fleet.Service 的公开面
type Fleet interface {
	State() fleet.State
	Archive(id string) fleet.State
	CloseIdle(pid float64, backend string) (fleet.State, error)
	Pause(id string) (fleet.State, error)
	Resume(id string) (fleet.State, error)
	SetAutoPause(on bool) fleet.State
	SetPolicy(mode string) fleet.State
}

var _ Fleet = (*fleet.Service)(nil)

func fleetNotPausable[Out any](st fleet.State, err error) (Out, error) {
	if errors.Is(err, fleet.ErrNotPausable) {
		var zero Out
		return zero, &contract.Error{Code: "FLEET_NOT_PAUSABLE", Message: "agent cannot be paused or resumed right now"}
	}
	throwIf(err)
	return contract.Transcode[Out](st)
}

// RegisterFleet 挂上 fleet.state / archive / closeIdle / pause / resume / setAutoPause / setPolicy（getter 返回 nil = UNAVAILABLE）
func RegisterFleet(r *contract.Router, get func() Fleet) {
	fl := func() Fleet { return need(get, "fleet") }
	contract.CallTyped(r, gen.ProcFleetState, plainFn(func(gen.FleetStateInputT) (gen.FleetStateOutputT, error) {
		return contract.Transcode[gen.FleetStateOutputT](fl().State())
	}))
	contract.CallTyped(r, gen.ProcFleetArchive, plainFn(func(in gen.FleetArchiveInputT) (gen.FleetArchiveOutputT, error) {
		return contract.Transcode[gen.FleetArchiveOutputT](fl().Archive(in.Id))
	}))
	contract.CallTyped(r, gen.ProcFleetCloseIdle, plainFn(func(in gen.FleetCloseIdleInputT) (gen.FleetCloseIdleOutputT, error) {
		st, err := fl().CloseIdle(in.Pid, in.Backend)
		if errors.Is(err, fleet.ErrNotIdle) {
			return gen.FleetCloseIdleOutput{}, &contract.Error{Code: "FLEET_NOT_IDLE", Message: "process is no longer an idle agent outside Nomi"}
		}
		if errors.Is(err, fleet.ErrCloseDenied) {
			return gen.FleetCloseIdleOutput{}, &contract.Error{Code: "FLEET_CLOSE_DENIED", Message: err.Error()}
		}
		if errors.Is(err, fleet.ErrCloseUnverified) {
			return gen.FleetCloseIdleOutput{}, &contract.Error{Code: "FLEET_CLOSE_UNVERIFIED", Message: "could not read the process table to confirm it is still idle"}
		}
		if errors.Is(err, fleet.ErrCloseFailed) {
			return gen.FleetCloseIdleOutput{}, &contract.Error{Code: "FLEET_CLOSE_FAILED", Message: err.Error()}
		}
		throwIf(err)
		return contract.Transcode[gen.FleetCloseIdleOutputT](st)
	}))
	contract.CallTyped(r, gen.ProcFleetPause, plainFn(func(in gen.FleetPauseInputT) (gen.FleetPauseOutputT, error) {
		return fleetNotPausable[gen.FleetPauseOutputT](fl().Pause(in.Id))
	}))
	contract.CallTyped(r, gen.ProcFleetResume, plainFn(func(in gen.FleetResumeInputT) (gen.FleetResumeOutputT, error) {
		return fleetNotPausable[gen.FleetResumeOutputT](fl().Resume(in.Id))
	}))
	contract.CallTyped(r, gen.ProcFleetSetAutoPause, plainFn(func(in gen.FleetSetAutoPauseInputT) (gen.FleetSetAutoPauseOutputT, error) {
		return contract.Transcode[gen.FleetSetAutoPauseOutputT](fl().SetAutoPause(in.Enabled))
	}))
	contract.CallTyped(r, gen.ProcFleetSetPolicy, plainFn(func(in gen.FleetSetPolicyInputT) (gen.FleetSetPolicyOutputT, error) {
		return contract.Transcode[gen.FleetSetPolicyOutputT](fl().SetPolicy(in.Mode))
	}))
}
