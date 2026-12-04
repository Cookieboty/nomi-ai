package probe

import (
	"net/http"
	"strings"
	"sync"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

func TestProbeUserAgent(t *testing.T) {
	orig := hostports.AppVersion
	t.Cleanup(func() { hostports.AppVersion = orig })
	hostports.AppVersion = "2.5.12"

	var mu sync.Mutex
	seen := map[string]string{}
	fetch := func(req *http.Request) (*http.Response, error) {
		mu.Lock()
		seen[req.Method+" "+req.URL.Path] = req.Header.Get("User-Agent")
		mu.Unlock()
		if req.Method == "GET" && strings.HasSuffix(req.URL.Path, "/models") {
			return probeTestResp(req, 200, `{"data":[{"id":"gpt-5.4"}]}`), nil
		}
		return probeTestResp(req, 200, minimalInferenceBody(req.URL.Path)), nil
	}

	bases := u.NewObj(
		"chat", "https://relay.example.test/v1",
		"responses", "https://relay.example.test/v1",
		"messages", "https://relay.example.test",
		"gemini", "https://relay.example.test/v1beta",
	)
	r := Detect(Options{
		Bases:     bases,
		Keys:      []Key{{ID: "k", Value: "sk-test"}},
		FetchImpl: fetch,
		LookupAll: probeTestLookup,
	})
	wires := r.Get("wires").(*u.Obj)
	for _, w := range []string{"chat", "responses", "messages", "gemini"} {
		ln := wires.Get(w).(*u.Obj)
		if ln.Get("ok") != true {
			t.Fatalf("%s probe failed: %s", w, u.Stringify(ln))
		}
	}
	if len(seen) < 5 {
		t.Fatalf("expected GET /models + 4 wire probes, got %v", seen)
	}
	for k, ua := range seen {
		if ua != "nomi/2.5.12" {
			t.Fatalf("probe %s User-Agent = %q, want nomi/2.5.12", k, ua)
		}
	}
}
