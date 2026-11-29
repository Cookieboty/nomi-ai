package codinghandlers

import (
	"context"
	"errors"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/coding/shadowgit"
)

// CheckpointStore is the workspace checkpoint storage subset needed by codinghandlers.
type CheckpointStore interface {
	Status(ctx context.Context, scopeID, turnID, workspaceRoot string) (shadowgit.StatusResult, error)
	Restore(ctx context.Context, scopeID, turnID, workspaceRoot string) (shadowgit.RestoreResult, error)
}

// CheckpointDeps configures typed checkpoint status/restore RPC handlers.
type CheckpointDeps struct {
	Store      CheckpointStore
	ResolveDir func(scopeID, cwd, projectID string) (string, error)
}

func derefOpt(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// RegisterCheckpoints mounts workspace.checkpointStatus and workspace.checkpointRestore using contract.CallTyped.
func RegisterCheckpoints(r *contract.Router, d CheckpointDeps) {
	if d.Store == nil || d.ResolveDir == nil {
		return
	}
	contract.CallTyped(r, gen.ProcWorkspaceCheckpointStatus, func(ctx context.Context, _ contract.Caller, in gen.WorkspaceCheckpointStatusInputT) (gen.WorkspaceCheckpointStatusOutputT, error) {
		if in.ScopeId == "" || in.TurnId == "" {
			return gen.WorkspaceCheckpointStatusOutput{Available: false, Files: []string{}}, nil
		}
		dir, err := d.ResolveDir(in.ScopeId, derefOpt(in.Cwd), derefOpt(in.ProjectId))
		if err != nil {
			var ce *contract.Error
			if errors.As(err, &ce) {
				return gen.WorkspaceCheckpointStatusOutput{}, ce
			}
			return gen.WorkspaceCheckpointStatusOutput{}, &contract.Error{Code: "CHECKPOINT_CWD_DENIED", Message: err.Error()}
		}
		st, err := d.Store.Status(ctx, in.ScopeId, in.TurnId, dir)
		if err != nil {
			return gen.WorkspaceCheckpointStatusOutput{Available: false, Files: []string{}}, nil
		}
		files := st.ChangedFiles
		if files == nil {
			files = []string{}
		}
		return gen.WorkspaceCheckpointStatusOutput{
			Available:    st.Available,
			ChangedCount: float64(len(files)),
			Files:        files,
		}, nil
	})

	contract.CallTyped(r, gen.ProcWorkspaceCheckpointRestore, func(ctx context.Context, _ contract.Caller, in gen.WorkspaceCheckpointRestoreInputT) (gen.WorkspaceCheckpointRestoreOutputT, error) {
		if in.ScopeId == "" || in.TurnId == "" {
			return gen.WorkspaceCheckpointRestoreOutput{Ok: false}, &contract.Error{Code: "BAD_INPUT", Message: "missing scopeId or turnId"}
		}
		dir, err := d.ResolveDir(in.ScopeId, derefOpt(in.Cwd), derefOpt(in.ProjectId))
		if err != nil {
			var ce *contract.Error
			if errors.As(err, &ce) {
				return gen.WorkspaceCheckpointRestoreOutput{}, ce
			}
			return gen.WorkspaceCheckpointRestoreOutput{}, &contract.Error{Code: "CHECKPOINT_CWD_DENIED", Message: err.Error()}
		}
		res, err := d.Store.Restore(ctx, in.ScopeId, in.TurnId, dir)
		if err != nil {
			msg := err.Error()
			return gen.WorkspaceCheckpointRestoreOutput{
				Ok:            false,
				RestoredCount: 0,
				Error:         &msg,
			}, nil
		}
		return gen.WorkspaceCheckpointRestoreOutput{
			Ok:            true,
			RestoredCount: float64(res.RestoredCount),
		}, nil
	})
}
