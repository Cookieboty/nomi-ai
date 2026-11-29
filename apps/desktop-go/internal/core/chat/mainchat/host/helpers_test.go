package host

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/chat/convstore"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/projects"
)

func migrationStore(userData string) *projects.Store {
	return projects.New(projects.Deps{
		File: filepath.Join(userData, "projects.json"),
		Check: func(d string) (string, string) {
			if st, err := os.Stat(d); err != nil || !st.IsDir() {
				return "", "missing"
			}
			r, _ := filepath.EvalSymlinks(d)
			return r, ""
		},
		Inside: func(c, p string) bool {
			r, err := filepath.Rel(p, c)
			return err == nil && filepath.IsLocal(r) || r == "."
		},
		Now: func() int64 { return 1 },
	})
}

func putConv(t *testing.T, conv *convstore.Store, meta map[string]any) {
	t.Helper()
	b, _ := json.Marshal(meta)
	if _, err := conv.Put(b, nil, nil); err != nil {
		t.Fatal(err)
	}
}
