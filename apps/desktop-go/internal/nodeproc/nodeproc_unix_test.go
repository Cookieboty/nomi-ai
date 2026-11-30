//go:build !windows

package nodeproc

import (
	"sync"
	"sync/atomic"
	"testing"
	"time"

	util "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

type rec struct {
	mu        sync.Mutex
	out, errs []string
	close     chan [2]any
}

func run(t *testing.T, file string, args []string, o Options) (*Child, *rec) {
	r := &rec{close: make(chan [2]any, 1)}
	o.Setup = func(c *Child) {
		c.OnStdout(func(s string) {
			r.mu.Lock()
			r.out = append(r.out, s)
			r.mu.Unlock()
		})
		c.OnError(func(e error) {
			r.mu.Lock()
			r.errs = append(r.errs, e.Error())
			r.mu.Unlock()
		})
		c.OnClose(func(code *int, sig string) {
			var cv any
			if code != nil {
				cv = *code
			}
			r.close <- [2]any{cv, sig}
		})
	}
	c := Spawn(file, args, o)
	return c, r
}

func wait(t *testing.T, r *rec) [2]any {
	select {
	case v := <-r.close:
		return v
	case <-time.After(10 * time.Second):
		t.Fatal("close timeout")
	}
	return [2]any{}
}

func TestSpawnENOENT(t *testing.T) {
	c, r := run(t, "definitely-not-a-cli-b7", nil, Options{})
	v := wait(t, r)
	r.mu.Lock()
	errs := append([]string(nil), r.errs...)
	r.mu.Unlock()
	if v[0] != -2 || v[1] != "" || len(errs) != 1 || errs[0] != "spawn definitely-not-a-cli-b7 ENOENT" || c.Pid != 0 {
		t.Fatalf("%v %v pid=%d", v, errs, c.Pid)
	}
	if *c.ExitCode() != -2 {
		t.Fatal(*c.ExitCode())
	}
}

func TestSpawnOutputAndExit(t *testing.T) {
	_, r := run(t, "sh", []string{"-c", "printf 'a\\nb'; exit 3"}, Options{})
	v := wait(t, r)
	if v[0] != 3 || v[1] != "" {
		t.Fatal(v)
	}
	all := ""
	r.mu.Lock()
	for _, s := range r.out {
		all += s
	}
	r.mu.Unlock()
	if all != "a\nb" {
		t.Fatalf("%q", all)
	}
}

func TestKillSIGTERM(t *testing.T) {
	c, r := run(t, "sleep", []string{"30"}, Options{})
	time.Sleep(50 * time.Millisecond)
	ok := c.Kill("")
	v := wait(t, r)
	if !ok || v[0] != nil || v[1] != "SIGTERM" || !c.Killed() {
		t.Fatal(ok, v)
	}
}

func TestDispatchThrowStopsListeners(t *testing.T) {
	var mu sync.Mutex
	var got []error
	restore := util.SetUncaught(func(e error) {
		mu.Lock()
		got = append(got, e)
		mu.Unlock()
	})
	defer restore()

	var second atomic.Int32
	r := &rec{close: make(chan [2]any, 1)}
	Spawn("sh", []string{"-c", "printf x"}, Options{
		Setup: func(c *Child) {
			c.OnStdout(func(string) { panic(util.JSError{Name: "TypeError", Message: "boom"}) })
			c.OnStdout(func(string) { second.Add(1) })
			c.OnClose(func(*int, string) { r.close <- [2]any{} })
		},
	})
	wait(t, r)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 || got[0].Error() != "boom" || second.Load() != 0 {
		t.Fatal(got, second.Load())
	}
}
