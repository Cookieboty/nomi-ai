//go:build !windows

package drivers

import (
	"sync"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/nodeproc"
)

func spawnSh(cmd string, args []string, cwd string) clisdk.ChildLike {
	return clisdk.ProcChild{Child: nodeproc.Spawn(cmd, args, nodeproc.Options{Cwd: cwd})}
}

func lineParser() func(string) []Ev {
	return func(l string) []Ev {
		if l == "null" {
			panic(util.JSError{Name: "TypeError", Message: "Cannot read properties of null (reading 'description')"})
		}
		if l == "done" {
			return []Ev{O("type", "done", "sessionId", "s1")}
		}
		return []Ev{O("type", "text-delta", "text", l)}
	}
}

func TestExecDriverTurn(t *testing.T) {
	var idMu sync.Mutex
	n := 0
	var evMu sync.Mutex
	var events []string
	d := NewExecDriver(ExecDriverOptions{
		Spawn: spawnSh, Command: "sh", Cwd: "/",
		Args:   func(TurnInput, *string) []string { return []string{"-c", "printf 'a\\nb\\ndone\\ntail'"} },
		Parser: lineParser,
		NewID: func() string {
			idMu.Lock()
			n++
			id := "t" + util.FormatNumber(float64(n))
			idMu.Unlock()
			return id
		},
	})
	d.On(func(e SessionEvent) {
		if e != nil {
			evMu.Lock()
			events = append(events, util.Stringify(e))
			evMu.Unlock()
		}
	})
	res, err := d.Send(TurnInput{Text: "hi"}).Wait()
	if err != nil {
		t.Fatal(err)
	}
	if got := util.Stringify(res); got != `{"turnId":"t1","stopReason":"end_turn","text":"abtail","sessionId":"s1"}` {
		t.Fatal(got)
	}
	evMu.Lock()
	gotEvents := append([]string(nil), events...)
	evMu.Unlock()
	if len(gotEvents) != 4 || gotEvents[3] != `{"kind":"harness","event":{"type":"text-delta","text":"tail"},"turnId":"t1","tail":true}` {
		t.Fatal(gotEvents)
	}
}

func TestExecDriverExitCodeAndENOENT(t *testing.T) {
	d := NewExecDriver(ExecDriverOptions{Spawn: spawnSh, Command: "sh", Parser: lineParser,
		Args: func(TurnInput, *string) []string { return []string{"-c", "exit 7"} }})
	_, err := d.Send(TurnInput{}).Wait()
	if err == nil || err.Error() != "exit code 7" {
		t.Fatal(err)
	}
	d2 := NewExecDriver(ExecDriverOptions{Spawn: spawnSh, Command: "no-such-cli-b7", Parser: lineParser,
		Args: func(TurnInput, *string) []string { return nil }})
	_, err = d2.Send(TurnInput{}).Wait()
	if err == nil || err.Error() != "spawn no-such-cli-b7 ENOENT" {
		t.Fatal(err)
	}
}

// 解析器在 stdout 'data' 监听里抛出 → util.ReportUncaught；本 chunk 余下行丢弃，解析器状态保留。
func TestExecDriverParserThrow(t *testing.T) {
	var mu sync.Mutex
	var uncaught []string
	restore := util.SetUncaught(func(e error) {
		mu.Lock()
		uncaught = append(uncaught, e.Error())
		mu.Unlock()
	})
	defer restore()

	d := NewExecDriver(ExecDriverOptions{Spawn: spawnSh, Command: "sh", Parser: lineParser,
		NewID: func() string { return "t" },
		Args: func(TurnInput, *string) []string {
			return []string{"-c", "printf 'a\\nnull\\nlost\\n'; sleep 0.2; printf 'b\\ndone\\n'"}
		}})
	res, _ := d.Send(TurnInput{}).Wait()
	mu.Lock()
	gotUncaught := append([]string(nil), uncaught...)
	mu.Unlock()
	if len(gotUncaught) != 1 {
		t.Fatal(gotUncaught)
	}
	if got := util.Stringify(res); got != `{"turnId":"t","stopReason":"end_turn","text":"ab","sessionId":"s1"}` {
		t.Fatal(got)
	}
}

func TestStreamJsonDriverControlAndTurn(t *testing.T) {
	// 回显 CLI：读一行 stdin，按类型回复
	script := `while IFS= read -r l; do case "$l" in
*control_request*) id=$(printf '%s' "$l" | sed 's/.*"request_id":"\([^"]*\)".*/\1/'); printf '{"type":"control_response","response":{"subtype":"success","request_id":"%s"}}\n' "$id";;
*'"type":"user"'*) printf 'x\ndone\n';;
esac; done`
	var idMu sync.Mutex
	n := 0
	d := NewStreamJsonDriver(StreamJsonDriverOptions{
		Child:     spawnSh("sh", []string{"-c", script}, ""),
		ParseLine: lineParser(),
		NewID: func() string {
			idMu.Lock()
			n++
			id := "id" + util.FormatNumber(float64(n))
			idMu.Unlock()
			return id
		},
	})
	if _, err := d.SetPermissionMode("plan").Wait(); err != nil {
		t.Fatal(err)
	}
	r, err := d.Send(TurnInput{Text: "hi"}).Wait()
	if err != nil || util.Stringify(r) != `{"turnId":"id2","stopReason":"end_turn","text":"x","sessionId":"s1"}` {
		t.Fatal(err, util.Stringify(r))
	}
	var healthMu sync.Mutex
	var health string
	d.On(func(e SessionEvent) {
		if e != nil && e.Get("kind") == "health" {
			healthMu.Lock()
			health = util.Stringify(e)
			healthMu.Unlock()
		}
	})
	it := d.Events()
	d.Close().Wait()
	for {
		if _, ok := it.Next(); !ok {
			break
		}
	}
	healthMu.Lock()
	gotHealth := health
	healthMu.Unlock()
	if gotHealth != `{"kind":"health","state":"exited","code":null}` {
		t.Fatal(gotHealth)
	}
}
