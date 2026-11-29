package harness

import (
	"sync"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// 委派标签空闲时用户接着对话：不算接手（结果照样回来源对话）；每轮的发起方记进 tab-finished
func TestDelegatedFollowUpOrigin(t *testing.T) {
	o := titleTestOrch(t)
	defer o.Dispose()
	var mu sync.Mutex
	var origins []string
	o.Events().On("tab-finished", func(v any) {
		mu.Lock()
		origins = append(origins, v.(TabFinished).Origin)
		mu.Unlock()
	})
	tab := o.CreateTab(util.NewObj("backend", "codex", "activate", false,
		"delegation", util.NewObj("goal", "g", "taskId", "task_9")))
	id := str(tab, "id")
	// 程序发的一轮（委派自己）
	awaitSend(t, o, id, "do the thing")
	// 用户在子任务里接着说
	if _, err := o.SendTab(id, "also add a test", nil, true).Wait(); err != nil {
		t.Fatal(err)
	}
	// 沙箱授权后的「请继续」
	o.mu.Lock()
	if o.nextOrigin == nil {
		o.nextOrigin = map[string]string{}
	}
	o.nextOrigin[id] = "sandbox"
	o.mu.Unlock()
	awaitSend(t, o, id, "continue")
	mu.Lock()
	gotOrigins := append([]string{}, origins...)
	mu.Unlock()
	if len(gotOrigins) != 3 || gotOrigins[0] != "" || gotOrigins[1] != "user" || gotOrigins[2] != "sandbox" {
		t.Fatalf("origins = %q", gotOrigins)
	}
	if d := o.tab(id).Get("delegation").(*util.Obj); truthy(d.Get("takenOver")) {
		t.Fatal("an idle follow-up from the user is not a takeover")
	}
}
