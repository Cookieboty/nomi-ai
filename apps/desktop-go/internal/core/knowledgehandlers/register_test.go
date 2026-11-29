package knowledgehandlers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/knowledge"
)

func callRouter(t *testing.T, r *contract.Router, name, inputJSON string) contract.ServerFrame {
	t.Helper()
	if inputJSON == "" {
		inputJSON = "null"
	}
	ch := make(chan contract.ServerFrame, 4)
	s := r.NewSession(context.Background(), contract.Caller{Surface: "chat"}, func(f contract.ServerFrame) { ch <- f })
	defer s.Close()
	s.Handle([]byte(`{"t":"req","id":"1","kind":"call","name":"` + name + `","input":` + inputJSON + `}`))
	select {
	case f := <-ch:
		return f
	case <-time.After(2 * time.Second):
		t.Fatalf("timeout waiting for %s", name)
		return contract.ServerFrame{}
	}
}

func callOK[Out any](t *testing.T, r *contract.Router, name, inputJSON string) Out {
	t.Helper()
	fr := callRouter(t, r, name, inputJSON)
	if fr.T != "res" {
		t.Fatalf("%s failed: %+v", name, fr.Error)
	}
	var out Out
	b, err := json.Marshal(fr.Output)
	if err != nil {
		t.Fatalf("%s marshal output: %v", name, err)
	}
	if err := json.Unmarshal(b, &out); err != nil {
		t.Fatalf("%s unmarshal output: %v (raw=%s)", name, err, b)
	}
	return out
}

func TestInstallCovers114(t *testing.T) {
	r := contract.NewRouter()
	n := Install(r, Services{})
	reg := r.Registered()
	if n != 114 || len(reg) != 114 {
		t.Fatalf("got n=%d len=%d, want 114", n, len(reg))
	}
	counts := map[string]int{}
	for name, kind := range reg {
		if kind != "call" {
			t.Errorf("procedure %s has kind %q, want call", name, kind)
		}
		ns := strings.SplitN(name, ".", 2)[0]
		counts[ns]++
		switch ns {
		case "kb", "mem", "sched", "local", "hub", "ext", "tasks", "connections":
		default:
			t.Errorf("unexpected namespace %s", name)
		}
	}
	core := counts["kb"] + counts["mem"] + counts["sched"] + counts["local"] + counts["hub"] + counts["ext"]
	if core != 77 || counts["tasks"] != 31 || counts["connections"] != 6 {
		t.Fatalf("unexpected counts: core=%d tasks=%d connections=%d (%v)", core, counts["tasks"], counts["connections"], counts)
	}
}

func TestNeedUnavailable(t *testing.T) {
	r := contract.NewRouter()
	Install(r, Services{})
	fr := callRouter(t, r, "kb.state", `{}`)
	if fr.T != "err" || fr.Error == nil || fr.Error.Code != "UNAVAILABLE" || fr.Error.Message != "Service 'kb' is not available" {
		t.Fatalf("got %+v", fr)
	}
	var ce *contract.Error
	if err := mapDomainError("KB", errors.New("plain")); err == nil || errors.As(err, &ce) {
		t.Fatalf("expected plain error passthrough, got %v", err)
	}
}

func TestErrorCodeMapping(t *testing.T) {
	if got := ErrorCode("KB", &knowledge.KbError{Code: "local_only"}); got != "KB_LOCAL_ONLY" {
		t.Fatal(got)
	}
	if got := ErrorCode("KB", &knowledge.KbError{Code: "weird"}); got == "KB_WEIRD" {
		t.Fatal("undeclared code must not map")
	}
}
