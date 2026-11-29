package codinghandlers

import (
	"encoding/json"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
)

// 视图建标签带来的内部字段（委派、沙箱预授权、账号、会话）一律丢掉，只留契约声明的
func TestTabCreateOptsFromInputDropsInternalFields(t *testing.T) {
	raw := []byte(`{
		"backend": "claude",
		"cwd": "/p",
		"projectId": "p1",
		"title": "x",
		"messages": [],
		"permissionMode": "default",
		"pluginId": "ext",
		"delegation": {"sandboxGrants": ["ssh", "cloud", "keys"], "githubAccess": true},
		"source": "thirdParty",
		"accountId": "a1",
		"cliSessionId": "s1",
		"modelOverride": "m",
		"activate": false
	}`)
	var in gen.HarnessTabCreateInputT
	if err := json.Unmarshal(raw, &in); err != nil {
		t.Fatalf("unmarshal input: %v", err)
	}
	out := tabCreateOptsFromInput(in)
	if out.Cwd != "" || out.Delegation != nil || out.Source != "" || out.AccountID != "" ||
		out.CliSessionID != "" || out.ModelOverride != "" || out.Activate != nil || out.Subagent != nil {
		t.Fatalf("internal fields must be dropped: %+v", out)
	}
	if out.Backend != "claude" || out.ProjectID != "p1" || out.Title != "x" || out.PermissionMode != "default" {
		t.Fatalf("declared fields not preserved: %+v", out)
	}
}
