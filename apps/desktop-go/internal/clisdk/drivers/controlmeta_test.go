package drivers

import (
	"sync"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestStreamJsonObservesInitializeMetadataWithoutWaiting(t *testing.T) {
	child := newFakeChild()
	var mu sync.Mutex
	var responses []*util.Obj
	d := NewStreamJsonDriver(StreamJsonDriverOptions{
		Child: child, ParseLine: func(string) []Ev { return nil },
		OnControlResponse: func(response *util.Obj) {
			mu.Lock()
			responses = append(responses, response)
			mu.Unlock()
		},
	})
	d.NotifyControl(O("subtype", "initialize"))
	request := child.messages()[0]
	child.send(O("type", "control_response", "response", O("subtype", "success", "request_id", request.Get("request_id"),
		"response", O("user_output_styles_dir", "launcher-config/output-styles"))))
	mu.Lock()
	rLen := len(responses)
	var firstDir any
	if rLen > 0 {
		firstDir = responses[0].Get("user_output_styles_dir")
	}
	mu.Unlock()
	if rLen != 1 || firstDir != "launcher-config/output-styles" {
		t.Fatal("fire-and-forget initialize metadata was discarded")
	}
	p := d.Control(O("subtype", "set_model", "model", "sonnet"))
	request = child.messages()[1]
	child.send(O("type", "control_response", "response", O("subtype", "success", "request_id", request.Get("request_id"), "response", O("ok", true))))
	if response, err := p.Wait(); err != nil || response.Get("ok") != true {
		t.Fatal("metadata observer broke a pending control response", err)
	}
	child.send(O("type", "control_response", "response", O("subtype", "error", "response", O("user_output_styles_dir", "bad"))))
	mu.Lock()
	rLen2 := len(responses)
	mu.Unlock()
	if rLen2 != 2 {
		t.Fatal("failed response was treated as configuration metadata")
	}
}
