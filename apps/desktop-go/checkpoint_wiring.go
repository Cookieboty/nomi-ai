package main

import (
	"context"
	"errors"
	"path/filepath"
	"strings"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/codinghandlers"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/desktop"
	mainchathost "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/mainchat/host"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/shadowgit"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
	util "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

var checkpointStore *shadowgit.Store

func initCheckpoints(router *contract.Router, userData string, d *desktop.Service, convs *convstore.Store) {
	checkpointStore = shadowgit.New(filepath.Join(userData, "shadow-git"))
	codinghandlers.RegisterCheckpoints(router, codinghandlers.CheckpointDeps{
		Store: checkpointStore,
		ResolveDir: func(scopeID, cwd, projectID string) (string, error) {
			return resolveCheckpointDir(d, convs, scopeID, cwd, projectID)
		},
	})
}

func resolveCheckpointDir(d *desktop.Service, convs *convstore.Store, scopeID, cwd, projectID string) (string, error) {
	if d == nil || d.Broker == nil {
		return "", errors.New("permission broker unavailable")
	}
	if projectID == "" && strings.HasPrefix(scopeID, "conv:") && convs != nil {
		convID := strings.TrimPrefix(scopeID, "conv:")
		projectID = mainchathost.ConversationProjectID(convs, convID)
	}
	if projectID != "" {
		ws := d.Broker.WorkspaceOf(projectID)
		if ws.Empty() {
			return "", errors.New("project workspace unavailable")
		}
		target := cwd
		if target == "" {
			target = ws.Primary
		}
		g := d.Broker.GuardIn(ws, target, "write", false)
		if !g.OK {
			return "", errors.New(g.Message)
		}
		return g.Real, nil
	}
	if strings.HasPrefix(scopeID, "tab:") && cwd == "" && harnessOrch != nil {
		tabID := strings.TrimPrefix(scopeID, "tab:")
		tabs, _ := jsrt.Call(harnessOrch.ListTabs).Get("tabs").([]any)
		for _, item := range tabs {
			if x, ok := item.(*util.Obj); ok && x != nil && util.Str(x.Get("id")) == tabID {
				cwd = util.Str(x.Get("cwd"))
				break
			}
		}
	}
	if cwd == "" {
		return "", errors.New("workspace directory not specified")
	}
	g := d.Broker.Guard(cwd, "write", false)
	if !g.OK {
		return "", errors.New(g.Message)
	}
	return g.Real, nil
}

func captureTabCheckpoint(tabID, turnID, cwd string) {
	if checkpointStore == nil || tabID == "" || turnID == "" || cwd == "" {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	_, _ = checkpointStore.Capture(ctx, "tab:"+tabID, turnID, cwd)
}

func cleanupTabCheckpoint(tabID string) {
	if checkpointStore == nil || tabID == "" {
		return
	}
	checkpointStore.DeleteScope("tab:" + tabID)
}

func captureConvCheckpoint(ctx context.Context, convID, turnID, cwd string) {
	if checkpointStore == nil || convID == "" || turnID == "" || cwd == "" {
		return
	}
	if ctx == nil {
		ctx = context.Background()
	}
	cctx, cancel := context.WithTimeout(ctx, 1500*time.Millisecond)
	defer cancel()
	_, _ = checkpointStore.Capture(cctx, "conv:"+convID, turnID, cwd)
}
