package gwstore

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/provider/usage"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/gateway/models"
)

func priceSyncAPI(n int) string {
	var b strings.Builder
	b.WriteString(`{"openai":{"id":"openai","models":{`)
	for i := 0; i < n; i++ {
		if i > 0 {
			b.WriteString(",")
		}
		fmt.Fprintf(&b, `"m-%03d":{"id":"m-%03d","name":"M %d","cost":{"input":%d,"output":%d},"limit":{"context":%d,"output":4096}}`, i, i, i, 1+i%5, 2+i%7, 100000+i*1000)
	}
	b.WriteString(`}}}`)
	return b.String()
}

// End-to-end: usage.PriceSync wired to the gateway via ModelsDataHooks updates the
// catalog overlay, and needsFull drops If-None-Match until the gateway has a catalog.
func TestModelsDataHooksWithPriceSync(t *testing.T) {
	models.SetCatalogOverlay(nil)
	t.Cleanup(func() { models.SetCatalogOverlay(nil) })
	ud := t.TempDir()
	s := NewService(filepath.Join(ud, "gateway"), fakeCipher{}, nil, nil)
	port := 0
	s.AttachRuntime(RuntimeDeps{Root: filepath.Join(ud, "gateway"), Port: &port, Lazy: true, Env: map[string]string{}})
	if err := s.Init(); err != nil {
		t.Fatal(err)
	}
	var writes []<-chan struct{}
	// 目录落盘后才生效（#185）：检查生效值前等后台写完
	drain := func() {
		for _, w := range writes {
			<-w
		}
	}
	t.Cleanup(drain)
	onData, needsFull := s.modelsDataHooks(func(w <-chan struct{}) { writes = append(writes, w) })
	if pOD, pNF := s.ModelsDataHooks(); pOD == nil || pNF == nil || !pNF() {
		t.Fatal("public hooks")
	}
	if !needsFull() {
		t.Fatal("needsFull should be true before any catalog sync")
	}
	// PriceSync.save writes in the background with no flush API, so its root lives
	// outside t.TempDir (whose cleanup fails on a racing write) and is removed with retries.
	usageRoot, err := os.MkdirTemp("", "gw-pricesync-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		for i := 0; i < 50 && os.RemoveAll(usageRoot) != nil; i++ {
			time.Sleep(20 * time.Millisecond)
		}
	})
	var inm []string
	body := priceSyncAPI(150)
	ps := usage.NewPriceSync(usage.PriceSyncDeps{
		Root:      usageRoot,
		OnData:    onData,
		NeedsFull: needsFull,
		FetchImpl: func(req *http.Request) (*http.Response, error) {
			inm = append(inm, req.Header.Get("If-None-Match"))
			return &http.Response{StatusCode: 200, Header: http.Header{"Etag": {`"v1"`}}, Body: io.NopCloser(strings.NewReader(body)), Request: req}, nil
		},
	})
	t.Cleanup(ps.WaitWrites)
	if r := ps.Sync(); !r.OK {
		t.Fatalf("first sync: %+v", r)
	}
	drain()
	if !s.HasCatalogSync() || needsFull() {
		t.Fatal("gateway catalog overlay not applied by PriceSync onData")
	}
	if n := models.CatalogSize(); n < 150 {
		t.Fatalf("catalog size %d", n)
	}
	ps.Sync()
	if len(inm) != 2 || inm[0] != "" || inm[1] != `"v1"` {
		t.Fatalf("If-None-Match sequence %q", inm)
	}
	// 第二次 200 也排了一次后台写，等它落完再模拟丢失，否则它会把覆盖层写回来（#209）
	drain()
	// catalog lost → force full download again
	models.SetCatalogOverlay(nil)
	ps.Sync()
	drain()
	if !s.HasCatalogSync() {
		t.Fatal("full re-download did not restore the catalog")
	}
	if len(inm) != 3 || inm[2] != "" {
		t.Fatalf("needsFull not honoured: %q", inm)
	}
	var nilSvc *Service
	od, nf := nilSvc.ModelsDataHooks()
	if od(nil) != nil || nf() {
		t.Fatal("nil gateway hooks must be no-op/false")
	}
	// applyModelsData(null) only warns (too few models) and keeps the catalog
	if err := onData(nil); err != nil || !s.HasCatalogSync() {
		t.Fatalf("apply(nil): err=%v synced=%v", err, s.HasCatalogSync())
	}
}
