package providers

import (
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/config"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestResolveRouterOneByPreset(t *testing.T) {
	p := &config.RuntimeProvider{Preset: "routerone", URLs: u.NewObj("chat", "https://gateway.routerone.ai/v1")}
	if s := SpecOf(p, ""); s.ID != "routerone" {
		t.Fatalf("spec = %q", s.ID)
	}
}

func TestResolveRouterOneByHost(t *testing.T) {
	p := &config.RuntimeProvider{URLs: u.NewObj("chat", "https://gateway.routerone.ai/v1")}
	s := SpecOf(p, "")
	if s.ID != "routerone" {
		t.Fatalf("spec = %q", s.ID)
	}
	if s.Resp == nil {
		t.Fatal("resp is nil")
	}
	want := []KeepAlive{{Field: "item_id", Equals: "SSE-Keep-Alive"}, {Field: "SSE-Keep-Alive", Equals: true}}
	if len(s.Resp.KeepAlive) != len(want) {
		t.Fatalf("keepAlive = %#v", s.Resp.KeepAlive)
	}
	for i := range want {
		if s.Resp.KeepAlive[i] != want[i] {
			t.Fatalf("keepAlive[%d] = %#v, want %#v", i, s.Resp.KeepAlive[i], want[i])
		}
	}
	if rule, ok := s.Resp.Events["response.metadata"]; !ok || !rule.Drop {
		t.Fatalf("events[response.metadata] = %#v, %v", rule, ok)
	}
}

func TestResolveAmuxUnchanged(t *testing.T) {
	for _, p := range []*config.RuntimeProvider{
		{Preset: "amux", URLs: u.NewObj("chat", "https://gateway.amux.ai/v1")},
		{URLs: u.NewObj("chat", "https://gateway.amux.ai/v1")},
	} {
		if s := SpecOf(p, ""); s.ID != "amux" {
			t.Fatalf("preset %q: spec = %q", p.Preset, s.ID)
		}
	}
	if !contains(Amux.Hosts, "gateway.amux.ai") {
		t.Fatalf("amux hosts = %v", Amux.Hosts)
	}
	if contains(Amux.Hosts, "gateway.routerone.ai") {
		t.Fatalf("amux hosts must not contain gateway.routerone.ai: %v", Amux.Hosts)
	}
	if !contains(RouterOne.Hosts, "gateway.routerone.ai") {
		t.Fatalf("routerone hosts = %v", RouterOne.Hosts)
	}
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}
