package knowledgehandlers

// connections.*：应用与账号（docs/features/scheduling-calendar.md）。

import (
	"bytes"
	"context"
	"encoding/json"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/connections"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
)

func registerConnections(r *contract.Router, sv Services) {
	contract.CallTyped(r, gen.ProcConnectionsList, callSlicePureSvc[connections.Service, gen.ConnectionsListInputT, gen.ConnectionsListOutputItem](sv.Conns, "connections", func(_ context.Context, s *connections.Service, _ gen.ConnectionsListInputT) []connections.Connection {
		return s.List()
	}))
	contract.CallTyped(r, gen.ProcConnectionsDetect, callMappedSvc[connections.Service, gen.ConnectionsDetectInputT, gen.ConnectionsDetectOutputT](sv.Conns, "connections", "CONNECTIONS", func(ctx context.Context, s *connections.Service, in gen.ConnectionsDetectInputT) (connections.DetectResult, error) {
		return s.Detect(ctx, derefStr(in.Host))
	}))
	contract.CallTyped(r, gen.ProcConnectionsAddGithub, callMappedSvc[connections.Service, gen.ConnectionsAddGithubInputT, gen.ConnectionsAddGithubOutputT](sv.Conns, "connections", "CONNECTIONS", func(ctx context.Context, s *connections.Service, raw gen.ConnectionsAddGithubInputT) (*connections.Connection, error) {
		var addIn connections.AddInput
		if trimmed := bytes.TrimSpace(raw); len(trimmed) > 0 && !bytes.Equal(trimmed, []byte("null")) {
			if err := json.Unmarshal(trimmed, &addIn); err != nil {
				return nil, badInput(err)
			}
		}
		return s.AddGithub(ctx, addIn)
	}))
	contract.CallTyped(r, gen.ProcConnectionsCheck, callMappedSvc[connections.Service, gen.ConnectionsCheckInputT, gen.ConnectionsCheckOutputT](sv.Conns, "connections", "CONNECTIONS", func(ctx context.Context, s *connections.Service, in gen.ConnectionsCheckInputT) (*connections.Connection, error) {
		return s.Check(ctx, in.Id)
	}))
	contract.CallTyped(r, gen.ProcConnectionsRebind, callMappedSvc[connections.Service, gen.ConnectionsRebindInputT, gen.ConnectionsRebindOutputT](sv.Conns, "connections", "CONNECTIONS", func(ctx context.Context, s *connections.Service, in gen.ConnectionsRebindInputT) (*connections.Connection, error) {
		before := ""
		if old := s.Get(in.Id); old != nil && old.Account != nil {
			before = old.Account.Login
		}
		c, err := s.Rebind(ctx, in.Id)
		if err != nil {
			return nil, err
		}
		// 真的换了账号：引用这条连接的任务都要重新授权（账号没变就不动授权）
		changed := c == nil || c.Account == nil || c.Account.Login != before
		if changed && sv.Tasks != nil {
			if t := sv.Tasks(); t != nil {
				for _, task := range t.List().Tasks {
					for _, g := range task.Grant.Connections {
						if g.ConnectionID == in.Id {
							_, _ = t.Command(task.ID, tasks.Command{Type: "revoke"})
							break
						}
					}
				}
			}
		}
		return c, nil
	}))
	contract.CallTyped(r, gen.ProcConnectionsRemove, callSvc[connections.Service, gen.ConnectionsRemoveInputT, gen.ConnectionsRemoveOutputT](sv.Conns, "connections", func(_ context.Context, s *connections.Service, in gen.ConnectionsRemoveInputT) (bool, error) {
		return s.Remove(in.Id), nil
	}))
}
