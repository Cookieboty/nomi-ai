package harness

import (
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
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
			defer o.Dispose()

			tab := o.CreateTab(util.NewObj("backend", "grok", "permissionMode", "manual", "activate", false))
			id := str(tab, "id")
			var mu sync.Mutex
			var refused []string
			var answered atomic.Int32
			off := o.Events().OnOff("event", func(v any) {
				x, _ := v.(*util.Obj)
				if x == nil || str(x, "tabId") != id {
					return
				}
				ev, _ := x.Get("event").(*util.Obj)
				if ev == nil || ev.Get("type") != "permission" {
					return
				}
				reqID := jsStr(ev.Get("id"))
				go func() {
					if IsExecutePlanID(reqID) {
						o.ReplyPermission(id, reqID, false, "denied", "deny")
						return
					}
					for _, bad := range []struct {
						allow bool
						opt   string
					}{{true, "made-up"}, {false, "allow-once"}, {true, "reject-once"}} {
						if o.ReplyPermissionOption(id, reqID, bad.allow, "", "", bad.opt) {
							mu.Lock()
							refused = append(refused, "accepted "+bad.opt)
							mu.Unlock()
						}
					}
					if o.ReplyPermissionOption(id, reqID, tc.allow, "", "", tc.optionID) {
						answered.Add(1)
					}
				}()
			})
			_, _ = o.SendTab(id, "run tool", nil, false).Wait()
			off()
			mu.Lock()
			refusedCopy := append([]string(nil), refused...)
			mu.Unlock()
			if len(refusedCopy) > 0 {
				t.Fatalf("invalid options must be refused: %v", refusedCopy)
			}
			if answered.Load() != 1 {
				t.Fatalf("valid option answered %d times, want 1", answered.Load())
			}
			msgs := o.TabMessages(id)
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
