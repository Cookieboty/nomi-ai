package drivers

import (
	"strings"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/util"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
)

// runPermissionTurn 起一个假 ACP 对端：session/prompt 时发一条带 allow_once / reject_once 的权限请求，
// 收到客户端答复后结束这一轮。respond 在权限事件上被调用，返回最终交给驱动的答复。
func runPermissionTurn(t *testing.T, respond func(d *AcpDriver, permID string, req *util.Obj)) (outcome *util.Obj, res Json) {
	t.Helper()
	jsrt.Run(func() {
		child := newFakeChild()
		child.onLine = func(msg *util.Obj) {
			id := msg.Get("id")
			if id == nil {
				return
			}
			method, _ := msg.Get("method").(string)
			switch method {
			case "initialize":
				child.send(O("jsonrpc", "2.0", "id", id, "result", O("protocolVersion", float64(1), "agentCapabilities", O())))
			case "session/new":
				child.send(O("jsonrpc", "2.0", "id", id, "result", O("sessionId", "s-1")))
			case "session/prompt":
				child.send(O("jsonrpc", "2.0", "id", "srv-perm", "method", "session/request_permission", "params", O(
					"sessionId", "s-1",
					"toolCall", O("toolCallId", "tc-1", "title", "Edit file", "rawInput", O(
						"command", "deploy --token ghp_abcdefghijklmnop", "env", O("API_KEY", "sk-secret-123456789"), "path", "a.txt")),
					"options", []any{
						O("optionId", "ok-once", "kind", "allow_once", "name", "Allow once"),
						O("optionId", "no-once", "kind", "reject_once", "name", "Reject"),
					},
				)))
				prev := child.onLine
				child.onLine = func(resp *util.Obj) {
					if resp.Get("id") == "srv-perm" {
						outcome = util.AsObj(getp(resp.Get("result"), "outcome"))
						child.onLine = prev
						child.send(O("jsonrpc", "2.0", "id", id, "result", O("stopReason", "end_turn")))
						return
					}
					if prev != nil {
						prev(resp)
					}
				}
			}
		}
		d := NewAcpDriver(AcpDriverOptions{Child: child})
		d.On(func(ev SessionEvent) {
			if ev != nil && ev.Get("kind") == "permission" {
				id, _ := ev.Get("id").(string)
				respond(d, id, util.AsObj(ev.Get("request")))
			}
		})
		if _, err := jsrt.Await(d.Start(clisdk.StartOptions{Cwd: "/w"})); err != nil {
			t.Fatalf("Start: %v", err)
		}
		r, err := jsrt.Await(d.Send(TurnInput{Text: "go"}))
		if err != nil {
			t.Fatalf("Send: %v", err)
		}
		res = r
	})
	return outcome, res
}

func TestAcpPermissionOptionMustBeOfferedAndMatchAllow(t *testing.T) {
	outcome, res := runPermissionTurn(t, func(d *AcpDriver, id string, _ *util.Obj) {
		if d.RespondPermission(id, O("optionId", "made-up", "allow", true)) {
			t.Fatalf("unknown optionId must be refused")
		}
		if d.RespondPermission(id, O("optionId", "ok-once", "allow", false)) {
			t.Fatalf("allow=false must not select an allow_* option")
		}
		if d.RespondPermission(id, O("optionId", "no-once", "allow", true)) {
			t.Fatalf("allow=true must not select a reject_* option")
		}
		if !d.HasPermission(id) {
			t.Fatalf("refused answers must keep the request pending")
		}
		if !d.RespondPermission(id, O("optionId", "no-once", "allow", false)) {
			t.Fatalf("matching reject option must be accepted")
		}
	})
	if outcome == nil || outcome.Get("optionId") != "no-once" || outcome.Get("outcome") != "selected" {
		t.Fatalf("outcome = %v", outcome)
	}
	if res == nil || res.Get("denied") != true {
		t.Fatalf("selecting a reject option must mark the turn denied, res = %v", res)
	}
}

func TestAcpPermissionOptionAllowSelectsOfferedOption(t *testing.T) {
	outcome, res := runPermissionTurn(t, func(d *AcpDriver, id string, _ *util.Obj) {
		if !d.RespondPermission(id, O("optionId", "ok-once", "allow", true)) {
			t.Fatalf("matching allow option must be accepted")
		}
	})
	if outcome == nil || outcome.Get("optionId") != "ok-once" {
		t.Fatalf("outcome = %v", outcome)
	}
	if res != nil && res.Get("denied") == true {
		t.Fatalf("allow option must not mark the turn denied")
	}
}

func TestAcpOptionAllowsClassification(t *testing.T) {
	cases := []struct {
		kind, id      string
		allows, known bool
	}{
		{"allow_once", "x", true, true},
		{"allow_always", "x", true, true},
		{"reject_once", "x", false, true},
		{"reject_always", "allow", false, true},
		{"deny", "x", false, true},
		{"", "deny-it", false, false},
		{"", "allow_always", false, false},
		{"weird", "allow", false, false},
	}
	for _, c := range cases {
		a, k := acpOptionAllows(c.kind)
		if a != c.allows || k != c.known {
			t.Errorf("acpOptionAllows(%q,%q) = %v,%v want %v,%v", c.kind, c.id, a, k, c.allows, c.known)
		}
	}
}

func TestAcpPermissionArgsPreviewIsRedacted(t *testing.T) {
	var preview string
	runPermissionTurn(t, func(d *AcpDriver, id string, req *util.Obj) {
		preview, _ = req.Get("argsPreview").(string)
		d.RespondPermission(id, O("optionId", "no-once", "allow", false))
	})
	if preview == "" || !strings.Contains(preview, "a.txt") {
		t.Fatalf("argsPreview missing non-secret content: %q", preview)
	}
	for _, leak := range []string{"ghp_abcdefghijklmnop", "sk-secret-123456789"} {
		if strings.Contains(preview, leak) {
			t.Fatalf("argsPreview leaked %q: %s", leak, preview)
		}
	}
}
