package knowledge

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
)

func TestSQLiteIndexCRUDAndHybridSearch(t *testing.T) {
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "index.db")
	idx := NewIndex(dbPath)
	t.Cleanup(func() { _ = idx.Close() })

	// 1. 写入中英文混合文档 + 向量
	d1 := &DocRec{
		ID:         "d1",
		SourceID:   "s1",
		Path:       "/docs/arch.md",
		Title:      "架构指南",
		Ext:        ".md",
		Mtime:      1001.5,
		Size:       128,
		IndexedAt:  1000,
		Status:     "ok",
		EmbedModel: "p1:m1",
		Chunks: []*ChunkRec{
			{ID: "d1:0", Text: "Go 内核通过 SQLite WAL 存储知识库分块和 foo_bar 标识符", Page: 1, Offset: 0, Vec: VecToB64([]float32{1, 0, 0})},
			{ID: "d1:1", Text: "第二段关于 SQLite 事务一致性和锁控制", Page: 2, Offset: 50, Vec: VecToB64([]float32{0.9, 0.1, 0})},
			{ID: "d1:2", Text: "第三段也提到了 SQLite 全文索引", Page: 3, Offset: 100, Vec: VecToB64([]float32{0.8, 0.2, 0})},
		},
	}
	d2 := &DocRec{
		ID:         "d2",
		SourceID:   "s2",
		Path:       "/docs/other.md",
		Title:      "其它来源",
		Ext:        ".md",
		Mtime:      1002.5,
		Size:       64,
		IndexedAt:  1001,
		Status:     "error",
		Error:      "parse failed",
		EmbedModel: "p1:m2",
		Chunks: []*ChunkRec{
			{ID: "d2:0", Text: "SQLite 在另一个模型和另一个来源下的记录", Offset: 0, Vec: VecToB64([]float32{1, 0, 0})},
		},
	}
	idx.Put(d1)
	idx.Put(d2)

	// List / BySource 轻量元数据不含分块正文但保留 ChunkCount
	list := idx.List()
	if len(list) != 2 || list[0].ID != "d1" || list[0].ChunkCount != 3 || len(list[0].Chunks) != 0 {
		t.Fatalf("unexpected List result: %+v", list)
	}
	got, ok := idx.Get("d1")
	if !ok || len(got.Chunks) != 3 || got.Chunks[0].Vec == "" {
		t.Fatalf("unexpected Get result: %+v ok=%v", got, ok)
	}
	st := idx.Stats()
	if st.Docs != 2 || st.Chunks != 4 || st.Vectors != 4 || st.Errors != 1 {
		t.Fatalf("unexpected Stats: %+v", st)
	}

	// 单文档 MaxPerDoc=2 限流 + 下划线标识符精确命中
	hits := idx.Search("foo_bar SQLite", SearchOpts{
		Limit:      10,
		QueryVec:   []float32{1, 0, 0},
		EmbedModel: "p1:m1",
		SourceIDs:  []string{"s1"},
		HasSources: true,
		MaxPerDoc:  2,
	})
	if len(hits) != 2 {
		t.Fatalf("expected 2 hits (MaxPerDoc=2), got %d: %+v", len(hits), hits)
	}
	if hits[0].DocID != "d1" || hits[0].ChunkID != "d1:0" {
		t.Fatalf("expected d1:0 ranked first, got %+v", hits)
	}

	// 中文分词检索 + HasSources 空允许列表返回空
	zhHits := idx.Search("内核存储", SearchOpts{Limit: 5, SourceIDs: []string{"s1"}, HasSources: true})
	if len(zhHits) == 0 || zhHits[0].ChunkID != "d1:0" {
		t.Fatalf("expected Chinese FTS5 hit d1:0, got %+v", zhHits)
	}
	emptyHits := idx.Search("SQLite", SearchOpts{Limit: 5, SourceIDs: []string{}, HasSources: true})
	if len(emptyHits) != 0 {
		t.Fatalf("expected empty hits when SourceIDs is empty with HasSources=true, got %+v", emptyHits)
	}

	// 删除来源清理
	if removed := idx.RemoveSource("s1"); removed != 1 {
		t.Fatalf("expected 1 removed for s1, got %d", removed)
	}
	if len(idx.Search("foo_bar", SearchOpts{Limit: 5})) != 0 {
		t.Fatal("expected FTS entries removed after RemoveSource")
	}

	// 关库后重新打开持久化验证
	if err := idx.Close(); err != nil {
		t.Fatal(err)
	}
	idx2 := NewIndex(dbPath)
	t.Cleanup(func() { _ = idx2.Close() })
	if len(idx2.List()) != 1 || idx2.List()[0].ID != "d2" {
		t.Fatalf("expected d2 persisted across reopen, got %+v", idx2.List())
	}
}

func TestLegacyJSONMigrationAndServiceDispose(t *testing.T) {
	root := t.TempDir()
	legacyPath := filepath.Join(root, "index.json")
	payload := map[string]any{
		"v": 1,
		"docs": []any{
			map[string]any{
				"id":         "leg1",
				"sourceId":   "src1",
				"path":       "/kb/readme.txt",
				"title":      "readme.txt",
				"ext":        ".txt",
				"mtime":      1234.0,
				"size":       42,
				"indexedAt":  999,
				"status":     "ok",
				"embedModel": "p:e",
				"chunks": []any{
					map[string]any{
						"id":     "leg1:0",
						"text":   "迁移自旧版 index.json 的重要内容",
						"offset": 0,
						"vec":    VecToB64([]float32{0.6, 0.8}),
					},
				},
			},
		},
	}
	b, _ := json.Marshal(payload)
	if err := os.WriteFile(legacyPath, b, 0o600); err != nil {
		t.Fatal(err)
	}
	// 残留 .tmp 应一并清理
	_ = os.WriteFile(legacyPath+".tmp", []byte("stale"), 0o600)
	// settings.json 带上 src1
	sb, _ := json.Marshal(KbSettings{
		Sources: []KbSource{{ID: "src1", Kind: "folder", Path: "/kb", Enabled: true}},
		TopK:    6,
	})
	if err := os.WriteFile(filepath.Join(root, "settings.json"), sb, 0o600); err != nil {
		t.Fatal(err)
	}

	svc := New(Deps{
		Root:    root,
		Desktop: &deps.NoopDesktop{B: &deps.FakeBroker{Allowed: []string{"/kb"}}},
	})
	// 验证 State() 和 Docs() 正确读出迁移后的分块数
	st := svc.State()
	if st.Stats.Docs != 1 || st.Stats.Chunks != 1 || st.Stats.Vectors != 1 {
		t.Fatalf("unexpected migrated stats: %+v", st.Stats)
	}
	if len(st.Sources) != 1 || st.Sources[0].Chunks != 1 {
		t.Fatalf("unexpected migrated source chunks count: %+v", st.Sources)
	}
	rows := svc.Docs("src1", "")
	if len(rows) != 1 || rows[0].Chunks != 1 || !rows[0].Vectors {
		t.Fatalf("unexpected Docs rows: %+v", rows)
	}
	res := svc.Search(context.Background(), "重要内容", 5)
	if len(res.Hits) != 1 || res.Hits[0].ChunkID != "leg1:0" {
		t.Fatalf("expected search hit after migration, got %+v", res)
	}
	if _, err := os.Stat(legacyPath + ".bak"); err != nil {
		t.Fatalf("expected legacy json renamed to .bak: %v", err)
	}
	if _, err := os.Stat(legacyPath + ".tmp"); !os.IsNotExist(err) {
		t.Fatalf("expected stale .tmp removed")
	}

	svc.Dispose()

	// 再次重启幂等性检查
	svc2 := New(Deps{Root: root, Desktop: &deps.NoopDesktop{B: &deps.FakeBroker{Allowed: []string{"/kb"}}}})
	if svc2.State().Stats.Docs != 1 {
		t.Fatalf("expected idempotent restart, got %+v", svc2.State().Stats)
	}
	svc2.Dispose()
}

func TestMemoryIndexSingleDocBM25(t *testing.T) {
	idx := NewIndex("")
	defer idx.Close()
	idx.Put(&DocRec{
		ID:       "only1",
		SourceID: "s",
		Path:     "/a.md",
		Title:    "部署指南",
		Status:   "ok",
		Chunks:   []*ChunkRec{{ID: "only1:0", Text: "使用 sqlite wal 模式"}},
	})
	hits := idx.Search("sqlite", SearchOpts{Limit: 3})
	if len(hits) != 1 || hits[0].Score <= 0 {
		t.Fatalf("expected positive score for single-doc FTS5 hit, got %+v", hits)
	}
}
