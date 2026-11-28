package drivers

import (
	"strings"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/util"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsrt"
)

func TestAcpStartResumeFailureIsReported(t *testing.T) {
	for _, tc := range []struct {
		name       string
		resumeResp func(id any, sid string) *util.Obj
		wantErrSub string
	}{
		{"resume error", func(id any, _ string) *util.Obj {
			return O("jsonrpc", "2.0", "id", id, "error", O("code", float64(-32000), "message", "gone"))
		}, "session/resume: "},
		{"mismatched session id", func(id any, _ string) *util.Obj {
			return O("jsonrpc", "2.0", "id", id, "result", O("sessionId", "someone-else"))
		}, "mismatched sessionId"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			jsrt.Run(func() {
				child := newFakeChild()
				child.onLine = func(msg *util.Obj) {
					id := msg.Get("id")
					if id == nil {
						return
					}
					switch m, _ := msg.Get("method").(string); m {
					case "initialize":
						child.send(O("jsonrpc", "2.0", "id", id, "result", O("protocolVersion", float64(1),
							"agentCapabilities", O("sessionCapabilities", O("resume", O())))))
					case "session/resume":
						child.send(tc.resumeResp(id, strQ(getp(msg.Get("params"), "sessionId"))))
					case "session/new":
						child.send(O("jsonrpc", "2.0", "id", id, "result", O("sessionId", "fresh")))
					}
				}
				d := NewAcpDriver(AcpDriverOptions{Child: child})
				prev := "old"
				res, err := jsrt.Await(d.Start(clisdk.StartOptions{Cwd: "/w", ResumeID: &prev}))
				if err != nil {
					t.Fatalf("Start: %v", err)
				}
				if res.Get("resumed") != false || res.Get("sessionId") != "fresh" {
					t.Fatalf("res = %v, want resumed=false on a new session", res)
				}
				why, _ := res.Get("resumeError").(string)
				if !strings.Contains(why, tc.wantErrSub) {
					t.Fatalf("resumeError = %q, want it to contain %q", why, tc.wantErrSub)
				}
			})
		})
	}
}
