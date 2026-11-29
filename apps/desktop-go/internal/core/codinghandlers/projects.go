package codinghandlers

// project.*：项目（core/projects）。文件夹的校验在 projects.Store 里（Check = 工作区根规则）。

import (
	"context"
	"errors"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/i18n"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/projects"
)

// projectErr：存储层的错误 → 契约错误码
func projectErr(err error) error {
	if errors.Is(err, projects.ErrNotFound) {
		return &contract.Error{Code: "PROJECT_NOT_FOUND", Message: err.Error()}
	}
	var fe *projects.FolderError
	if errors.As(err, &fe) {
		msg := fe.Reason
		if other, ok := strings.CutPrefix(fe.Reason, "nested:"); ok {
			msg = i18n.T("electron.common.project-folder-nested", fe.Dir, other)
		} else if fe.Dir != "" {
			msg = i18n.T("electron.common.project-folder-denied", fe.Dir, fe.Reason)
		}
		return &contract.Error{Code: "PROJECT_FOLDER_DENIED", Message: msg}
	}
	return err
}

func projectFoldersOrEmpty(folders []string) []string {
	if folders == nil {
		return []string{}
	}
	return folders
}

func toProjectListItem(v projects.View) gen.ProjectListOutputItem {
	return gen.ProjectListOutputItem{
		Id:        v.ID,
		Name:      v.Name,
		Primary:   v.Primary,
		Folders:   projectFoldersOrEmpty(v.Folders),
		Missing:   v.Missing,
		CreatedAt: float64(v.CreatedAt),
		UpdatedAt: float64(v.UpdatedAt),
	}
}

func toProjectCreateOutput(v projects.View) gen.ProjectCreateOutput {
	return gen.ProjectCreateOutput{
		Id:        v.ID,
		Name:      v.Name,
		Primary:   v.Primary,
		Folders:   projectFoldersOrEmpty(v.Folders),
		Missing:   v.Missing,
		CreatedAt: float64(v.CreatedAt),
		UpdatedAt: float64(v.UpdatedAt),
	}
}

func toProjectUpdateOutput(v projects.View) gen.ProjectUpdateOutput {
	return gen.ProjectUpdateOutput{
		Id:        v.ID,
		Name:      v.Name,
		Primary:   v.Primary,
		Folders:   projectFoldersOrEmpty(v.Folders),
		Missing:   v.Missing,
		CreatedAt: float64(v.CreatedAt),
		UpdatedAt: float64(v.UpdatedAt),
	}
}

// RegisterProjects：s 为 nil 时不注册（过程由 procs 补成 UNAVAILABLE）
func RegisterProjects(r *contract.Router, s *projects.Store) {
	if s == nil {
		return
	}
	contract.CallTyped(r, gen.ProcProjectList, func(context.Context, contract.Caller, gen.ProjectListInputT) (gen.ProjectListOutputT, error) {
		views := s.List()
		out := make([]gen.ProjectListOutputItem, 0, len(views))
		for _, v := range views {
			out = append(out, toProjectListItem(v))
		}
		return out, nil
	})
	contract.CallTyped(r, gen.ProcProjectCreate, func(_ context.Context, _ contract.Caller, in gen.ProjectCreateInput) (gen.ProjectCreateOutput, error) {
		name := ""
		if in.Name != nil {
			name = *in.Name
		}
		v, err := s.Create(name, in.Primary, in.Folders)
		if err != nil {
			return gen.ProjectCreateOutput{}, projectErr(err)
		}
		return toProjectCreateOutput(v), nil
	})
	contract.CallTyped(r, gen.ProcProjectUpdate, func(_ context.Context, _ contract.Caller, in gen.ProjectUpdateInput) (gen.ProjectUpdateOutput, error) {
		v, err := s.Update(in.Id, in.Name, in.Primary, in.Folders, in.Folders != nil)
		if err != nil {
			return gen.ProjectUpdateOutput{}, projectErr(err)
		}
		return toProjectUpdateOutput(v), nil
	})
	contract.CallTyped(r, gen.ProcProjectRemove, func(_ context.Context, _ contract.Caller, in gen.ProjectRemoveInput) (gen.ProjectRemoveOutputT, error) {
		if err := s.Remove(in.Id); err != nil {
			return nil, projectErr(err)
		}
		return nil, nil
	})
}
