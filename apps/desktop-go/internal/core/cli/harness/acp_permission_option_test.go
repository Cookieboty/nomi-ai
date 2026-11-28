package harness

import (
	"strings"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/util"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
)

// 标签路径：optionId 必须是这次请求下发的选项且与 allow 一致；不合格的答复返回 false，请求保持待定。
func TestAcpTabPermissionOptionValidated(t *testing.T) {
	for _, tc := range []struct {
		name     string
		allow    bool
		optionID string
		wantText bool
	}{
		{"allow option", true, "allow-once", true},
		{"reject option", false, "reject-once", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("NOMI_MOCK_GROK_PERM", "1")
			o, _ := grokAcpTestOrch(t)
			defer jsrt.Run(o.Dispose)

			tab := jsrt.Call(func() *util.Obj {
				return o.CreateTab(util.NewObj("backend", "grok", "permissionMode", "manual", "activate", false))
			})
			id := str(tab, "id")
			var refused []string
			answered := 0
			off := jsrt.Call(func() func() {
				return o.Events().OnOff("event", func(v any) {
					x, _ := v.(*util.Obj)
					if x == nil || str(x, "tabId") != id {
						return
					}
					ev, _ := x.Get("event").(*util.Obj)
					if ev == nil || ev.Get("type") != "permission" {
						return
					}
					reqID := jsStr(ev.Get("id"))
					jsrt.QueueMicrotask(func() {
						if IsExecutePlanID(reqID) {
							o.ReplyPermission(id, reqID, false, "denied", "deny")
							return
						}
						for _, bad := range []struct {
							allow bool
							opt   string
						}{{true, "made-up"}, {false, "allow-once"}, {true, "reject-once"}} {
							if o.ReplyPermissionOption(id, reqID, bad.allow, "", "", bad.opt) {
								refused = append(refused, "accepted "+bad.opt)
							}
						}
						if o.ReplyPermissionOption(id, reqID, tc.allow, "", "", tc.optionID) {
							answered++
						}
					})
				})
			})
			p := jsrt.Call(func() *jsrt.Promise[*util.Obj] { return o.SendTab(id, "run tool", nil, false) })
			_, _ = jsrt.Block(p)
			jsrt.Run(off)
			if len(refused) > 0 {
				t.Fatalf("invalid options must be refused: %v", refused)
			}
			if answered != 1 {
				t.Fatalf("valid option answered %d times, want 1", answered)
			}
			msgs := jsrt.Call(func() []*util.Obj { return o.TabMessages(id) })
			got := ""
			if len(msgs) > 0 {
				got = str(msgs[len(msgs)-1], "content")
			}
			if has := strings.Contains(got, "【Mock Grok】acp"); has != tc.wantText {
				t.Fatalf("last message %q, want reply=%v", got, tc.wantText)
			}
		})
	}
}
