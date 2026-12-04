package shellhandlers

import "testing"

func TestRuntimeListenersRemoveByIDDoesNotCrossRemoveClosures(t *testing.T) {
	var l RuntimeListeners
	var got []string
	mk := func(tag string) func(string) {
		return func(id string) {
			got = append(got, tag+":"+id)
		}
	}
	off1 := l.AddChanged(mk("first"))
	off2 := l.AddChanged(mk("second"))
	off2()
	l.changedNotify("c1")
	if len(got) != 1 || got[0] != "first:c1" {
		t.Fatalf("expected only first listener to remain, got %v", got)
	}
	off1()
	got = nil
	l.changedNotify("c2")
	if len(got) != 0 {
		t.Fatalf("expected no listeners after off1, got %v", got)
	}
}
