package knowledge

import (
	"database/sql"
	"encoding/binary"
	"encoding/json"
	"errors"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

type ChunkRec struct {
	ID     string `json:"id"`
	Text   string `json:"text"`
	Page   int    `json:"page,omitempty"`
	Offset int    `json:"offset"`
	// Vec：base64 Float32 向量
	Vec     string    `json:"vec,omitempty"`
	decoded []float32 `json:"-"`
}

type DocRec struct {
	ID         string      `json:"id"`
	SourceID   string      `json:"sourceId"`
	Path       string      `json:"path"`
	Title      string      `json:"title"`
	Ext        string      `json:"ext"`
	Mtime      float64     `json:"mtime"`
	Size       int64       `json:"size"`
	IndexedAt  int64       `json:"indexedAt"`
	Status     string      `json:"status"`
	Error      string      `json:"error,omitempty"`
	Ocr        bool        `json:"ocr,omitempty"`
	EmbedModel string      `json:"embedModel,omitempty"`
	Chunks     []*ChunkRec `json:"chunks"`
	// ChunkCount 在 List/BySource 轻量元数据查询时记录分块数，避免加载分块正文与向量。
	ChunkCount int `json:"-"`
}

type Hit struct {
	ChunkID string  `json:"chunkId"`
	DocID   string  `json:"docId"`
	Path    string  `json:"path"`
	Title   string  `json:"title"`
	Page    int     `json:"page,omitempty"`
	Text    string  `json:"text"`
	Score   float64 `json:"score"`
}

type IndexStats struct {
	Docs    int `json:"docs"`
	Chunks  int `json:"chunks"`
	Vectors int `json:"vectors"`
	Errors  int `json:"errors"`
}

// KnowledgeIndex：文档 → 分块 → SQLite (WAL + FTS5) + 向量混合索引
type KnowledgeIndex struct {
	mu     sync.RWMutex
	file   string
	db     *sql.DB
	closed bool
}

var memIndexSeq atomic.Uint64

func resolveIndexPaths(file string) (dbFile, legacyJSON string) {
	if file == "" {
		return "", ""
	}
	if strings.HasSuffix(strings.ToLower(file), ".json") {
		legacyJSON = file
		if strings.EqualFold(filepath.Base(file), "index.json") {
			dbFile = filepath.Join(filepath.Dir(file), "index.db")
		} else {
			dbFile = file[:len(file)-len(".json")] + ".db"
		}
		return dbFile, legacyJSON
	}
	return file, filepath.Join(filepath.Dir(file), "index.json")
}

func sqliteFileURI(file string) string {
	p := filepath.ToSlash(file)
	if len(p) > 1 && p[1] == ':' {
		p = "/" + p
	}
	return "file:" + (&url.URL{Path: p}).EscapedPath()
}

func NewIndex(file string) *KnowledgeIndex {
	dbFile, legacyJSON := resolveIndexPaths(file)
	var dsn string
	if dbFile == "" {
		seq := strconv.FormatUint(memIndexSeq.Add(1), 10)
		dsn = "file:kb_mem_" + seq + "?mode=memory&_foreign_keys=on&_txlock=immediate"
	} else {
		if err := os.MkdirAll(filepath.Dir(dbFile), 0o700); err != nil {
			return &KnowledgeIndex{file: dbFile, closed: true}
		}
		dsn = sqliteFileURI(dbFile) + "?_busy_timeout=5000&_journal_mode=WAL&_synchronous=NORMAL&_foreign_keys=on&_txlock=immediate"
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return &KnowledgeIndex{file: dbFile, closed: true}
	}
	db.SetMaxOpenConns(1)
	if err := initSchema(db); err != nil {
		_ = db.Close()
		return &KnowledgeIndex{file: dbFile, closed: true}
	}
	x := &KnowledgeIndex{file: dbFile, db: db}
	if legacyJSON != "" {
		x.migrateLegacyJSON(legacyJSON)
	}
	return x
}

func initSchema(db *sql.DB) error {
	stmts := []string{
		`CREATE TABLE IF NOT EXISTS meta (
			k TEXT PRIMARY KEY,
			v TEXT NOT NULL
		)`,
		`CREATE TABLE IF NOT EXISTS docs (
			seq INTEGER PRIMARY KEY AUTOINCREMENT,
			id TEXT UNIQUE NOT NULL,
			source_id TEXT NOT NULL,
			path TEXT NOT NULL,
			title TEXT NOT NULL,
			ext TEXT NOT NULL,
			mtime REAL NOT NULL,
			size INTEGER NOT NULL,
			indexed_at INTEGER NOT NULL,
			status TEXT NOT NULL,
			error TEXT NOT NULL DEFAULT '',
			ocr INTEGER NOT NULL DEFAULT 0,
			embed_model TEXT NOT NULL DEFAULT '',
			chunk_count INTEGER NOT NULL DEFAULT 0
		)`,
		`CREATE INDEX IF NOT EXISTS idx_docs_source ON docs(source_id)`,
		`CREATE TABLE IF NOT EXISTS chunks (
			id TEXT PRIMARY KEY,
			doc_id TEXT NOT NULL REFERENCES docs(id) ON DELETE CASCADE,
			ord INTEGER NOT NULL,
			text TEXT NOT NULL,
			page INTEGER NOT NULL DEFAULT 0,
			offset INTEGER NOT NULL DEFAULT 0,
			vec BLOB
		)`,
		`CREATE INDEX IF NOT EXISTS idx_chunks_doc_ord ON chunks(doc_id, ord)`,
		`CREATE VIRTUAL TABLE IF NOT EXISTS chunks_fts USING fts5(chunk_id UNINDEXED, tokens, tokenize="unicode61 tokenchars '_'")`,
	}
	for _, stmt := range stmts {
		if _, err := db.Exec(stmt); err != nil {
			return err
		}
	}
	return nil
}

func (x *KnowledgeIndex) Close() error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed {
		return nil
	}
	x.closed = true
	if x.db == nil {
		return nil
	}
	err := x.db.Close()
	x.db = nil
	return err
}

func (x *KnowledgeIndex) Save() error {
	return nil
}

func encodeVecBytes(v []float32) []byte {
	if len(v) == 0 {
		return nil
	}
	b := make([]byte, 4*len(v))
	for i, f := range v {
		binary.LittleEndian.PutUint32(b[4*i:], math.Float32bits(f))
	}
	return b
}

func decodeVecBytes(b []byte) []float32 {
	if len(b) < 4 {
		return nil
	}
	out := make([]float32, len(b)/4)
	for i := range out {
		out[i] = math.Float32frombits(binary.LittleEndian.Uint32(b[4*i:]))
	}
	return out
}

func renameWithRetry(src, dst string) error {
	_ = os.Remove(dst)
	var err error
	for i := 0; i < 5; i++ {
		if err = os.Rename(src, dst); err == nil {
			return nil
		}
		if runtime.GOOS != "windows" {
			break
		}
		time.Sleep(30 * time.Millisecond)
	}
	return err
}

func (x *KnowledgeIndex) migrateLegacyJSON(legacyJSON string) {
	_ = os.Remove(legacyJSON + ".tmp")

	var done string
	err := x.db.QueryRow(`SELECT v FROM meta WHERE k = 'migrated_v1'`).Scan(&done)
	if err == nil && done == "1" {
		if _, stErr := os.Stat(legacyJSON); stErr == nil {
			_ = renameWithRetry(legacyJSON, legacyJSON+".bak")
		}
		return
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return
	}

	b, readErr := os.ReadFile(legacyJSON)
	if readErr != nil {
		if os.IsNotExist(readErr) {
			_, _ = x.db.Exec(`INSERT OR REPLACE INTO meta(k, v) VALUES('migrated_v1', '1')`)
		}
		return
	}

	var j struct {
		V    any               `json:"v"`
		Docs []json.RawMessage `json:"docs"`
	}
	if json.Unmarshal(b, &j) != nil || j.V != float64(1) || j.Docs == nil {
		_ = renameWithRetry(legacyJSON, legacyJSON+".corrupt")
		_, _ = x.db.Exec(`INSERT OR REPLACE INTO meta(k, v) VALUES('migrated_v1', '1')`)
		return
	}

	tx, err := x.db.Begin()
	if err != nil {
		return
	}
	defer func() { _ = tx.Rollback() }()

	for _, raw := range j.Docs {
		var probe map[string]any
		if json.Unmarshal(raw, &probe) != nil || probe == nil {
			continue
		}
		if _, ok := probe["id"].(string); !ok {
			continue
		}
		if _, ok := probe["chunks"].([]any); !ok {
			continue
		}
		var d DocRec
		if json.Unmarshal(raw, &d) == nil {
			if err := putTx(tx, &d); err != nil {
				return
			}
		}
	}
	if _, err := tx.Exec(`INSERT OR REPLACE INTO meta(k, v) VALUES('migrated_v1', '1')`); err != nil {
		return
	}
	if err := tx.Commit(); err != nil {
		return
	}
	_ = renameWithRetry(legacyJSON, legacyJSON+".bak")
}

func putTx(tx *sql.Tx, d *DocRec) error {
	if _, err := tx.Exec(`DELETE FROM chunks_fts WHERE chunk_id IN (SELECT id FROM chunks WHERE doc_id = ?)`, d.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM docs WHERE id = ?`, d.ID); err != nil {
		return err
	}
	chunks := d.Chunks
	if chunks == nil {
		chunks = []*ChunkRec{}
	}
	ocrInt := 0
	if d.Ocr {
		ocrInt = 1
	}
	if _, err := tx.Exec(
		`INSERT INTO docs(id, source_id, path, title, ext, mtime, size, indexed_at, status, error, ocr, embed_model, chunk_count)
		 VALUES(?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.SourceID, d.Path, d.Title, d.Ext, d.Mtime, d.Size, d.IndexedAt, d.Status, d.Error, ocrInt, d.EmbedModel, len(chunks),
	); err != nil {
		return err
	}
	if len(chunks) == 0 {
		return nil
	}
	stmtChunk, err := tx.Prepare(`INSERT INTO chunks(id, doc_id, ord, text, page, offset, vec) VALUES(?, ?, ?, ?, ?, ?, ?)`)
	if err != nil {
		return err
	}
	defer stmtChunk.Close()
	stmtFTS, err := tx.Prepare(`INSERT INTO chunks_fts(chunk_id, tokens) VALUES(?, ?)`)
	if err != nil {
		return err
	}
	defer stmtFTS.Close()

	for i, c := range chunks {
		vec := c.decoded
		if vec == nil && c.Vec != "" {
			vec = B64ToVec(c.Vec)
			c.decoded = vec
		}
		var vecBlob any
		if len(vec) > 0 {
			vecBlob = encodeVecBytes(vec)
		}
		if _, err := stmtChunk.Exec(c.ID, d.ID, i, c.Text, c.Page, c.Offset, vecBlob); err != nil {
			return err
		}
		toks := strings.Join(Tokenize(d.Title+"\n"+c.Text), " ")
		if _, err := stmtFTS.Exec(c.ID, toks); err != nil {
			return err
		}
	}
	return nil
}

func (x *KnowledgeIndex) Get(id string) (*DocRec, bool) {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.closed || x.db == nil {
		return nil, false
	}
	var d DocRec
	var ocrInt int
	err := x.db.QueryRow(
		`SELECT id, source_id, path, title, ext, mtime, size, indexed_at, status, error, ocr, embed_model, chunk_count
		 FROM docs WHERE id = ?`, id,
	).Scan(&d.ID, &d.SourceID, &d.Path, &d.Title, &d.Ext, &d.Mtime, &d.Size, &d.IndexedAt, &d.Status, &d.Error, &ocrInt, &d.EmbedModel, &d.ChunkCount)
	if err != nil {
		return nil, false
	}
	d.Ocr = ocrInt != 0
	d.Chunks = []*ChunkRec{}
	rows, err := x.db.Query(`SELECT id, text, page, offset, vec FROM chunks WHERE doc_id = ? ORDER BY ord ASC`, id)
	if err != nil {
		return &d, true
	}
	defer rows.Close()
	for rows.Next() {
		var c ChunkRec
		var blob []byte
		if err := rows.Scan(&c.ID, &c.Text, &c.Page, &c.Offset, &blob); err == nil {
			if len(blob) > 0 {
				c.decoded = decodeVecBytes(blob)
				c.Vec = VecToB64(c.decoded)
			}
			d.Chunks = append(d.Chunks, &c)
		}
	}
	d.ChunkCount = len(d.Chunks)
	return &d, true
}

func scanDocsRows(rows *sql.Rows) []*DocRec {
	out := []*DocRec{}
	for rows.Next() {
		var d DocRec
		var ocrInt int
		if err := rows.Scan(&d.ID, &d.SourceID, &d.Path, &d.Title, &d.Ext, &d.Mtime, &d.Size, &d.IndexedAt, &d.Status, &d.Error, &ocrInt, &d.EmbedModel, &d.ChunkCount); err == nil {
			d.Ocr = ocrInt != 0
			d.Chunks = []*ChunkRec{}
			out = append(out, &d)
		}
	}
	return out
}

func (x *KnowledgeIndex) List() []*DocRec {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.closed || x.db == nil {
		return []*DocRec{}
	}
	rows, err := x.db.Query(
		`SELECT id, source_id, path, title, ext, mtime, size, indexed_at, status, error, ocr, embed_model, chunk_count
		 FROM docs ORDER BY seq ASC`,
	)
	if err != nil {
		return []*DocRec{}
	}
	defer rows.Close()
	return scanDocsRows(rows)
}

func (x *KnowledgeIndex) BySource(sourceID string) []*DocRec {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.closed || x.db == nil {
		return []*DocRec{}
	}
	rows, err := x.db.Query(
		`SELECT id, source_id, path, title, ext, mtime, size, indexed_at, status, error, ocr, embed_model, chunk_count
		 FROM docs WHERE source_id = ? ORDER BY seq ASC`, sourceID,
	)
	if err != nil {
		return []*DocRec{}
	}
	defer rows.Close()
	return scanDocsRows(rows)
}

func (x *KnowledgeIndex) Put(d *DocRec) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed || x.db == nil || d == nil {
		return
	}
	if d.Chunks == nil {
		d.Chunks = []*ChunkRec{}
	}
	tx, err := x.db.Begin()
	if err != nil {
		return
	}
	if err := putTx(tx, d); err != nil {
		_ = tx.Rollback()
		return
	}
	_ = tx.Commit()
}

func (x *KnowledgeIndex) Remove(id string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed || x.db == nil {
		return
	}
	tx, err := x.db.Begin()
	if err != nil {
		return
	}
	if _, err := tx.Exec(`DELETE FROM chunks_fts WHERE chunk_id IN (SELECT id FROM chunks WHERE doc_id = ?)`, id); err != nil {
		_ = tx.Rollback()
		return
	}
	if _, err := tx.Exec(`DELETE FROM docs WHERE id = ?`, id); err != nil {
		_ = tx.Rollback()
		return
	}
	_ = tx.Commit()
}

func (x *KnowledgeIndex) RemoveSource(sourceID string) int {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed || x.db == nil {
		return 0
	}
	tx, err := x.db.Begin()
	if err != nil {
		return 0
	}
	if _, err := tx.Exec(`DELETE FROM chunks_fts WHERE chunk_id IN (SELECT c.id FROM chunks c JOIN docs d ON c.doc_id = d.id WHERE d.source_id = ?)`, sourceID); err != nil {
		_ = tx.Rollback()
		return 0
	}
	res, err := tx.Exec(`DELETE FROM docs WHERE source_id = ?`, sourceID)
	if err != nil {
		_ = tx.Rollback()
		return 0
	}
	if err := tx.Commit(); err != nil {
		return 0
	}
	n, _ := res.RowsAffected()
	return int(n)
}

func (x *KnowledgeIndex) Clear() {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed || x.db == nil {
		return
	}
	tx, err := x.db.Begin()
	if err != nil {
		return
	}
	if _, err := tx.Exec(`DELETE FROM chunks_fts`); err != nil {
		_ = tx.Rollback()
		return
	}
	if _, err := tx.Exec(`DELETE FROM docs`); err != nil {
		_ = tx.Rollback()
		return
	}
	_ = tx.Commit()
}

func (x *KnowledgeIndex) Stats() IndexStats {
	x.mu.RLock()
	defer x.mu.RUnlock()
	if x.closed || x.db == nil {
		return IndexStats{}
	}
	var s IndexStats
	_ = x.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN status = 'error' THEN 1 ELSE 0 END), 0) FROM docs`).Scan(&s.Docs, &s.Errors)
	_ = x.db.QueryRow(`SELECT COUNT(*), COALESCE(SUM(CASE WHEN vec IS NOT NULL THEN 1 ELSE 0 END), 0) FROM chunks`).Scan(&s.Chunks, &s.Vectors)
	return s
}

type SearchOpts struct {
	Limit      int
	QueryVec   []float32
	EmbedModel string
	SourceIDs  []string
	HasSources bool
	MaxPerDoc  int
}

func sourceClause(alias string, sourceIDs []string) (string, []any) {
	if len(sourceIDs) == 0 {
		return "", nil
	}
	ph := make([]string, len(sourceIDs))
	args := make([]any, len(sourceIDs))
	for i, s := range sourceIDs {
		ph[i] = "?"
		args[i] = s
	}
	return " AND " + alias + ".source_id IN (" + strings.Join(ph, ",") + ")", args
}

func ftsMatchExpr(query string) string {
	seen := map[string]bool{}
	var parts []string
	for _, tok := range Tokenize(query) {
		if seen[tok] {
			continue
		}
		seen[tok] = true
		escaped := strings.ReplaceAll(tok, `"`, `""`)
		parts = append(parts, `"`+escaped+`"`)
	}
	return strings.Join(parts, " OR ")
}

func (x *KnowledgeIndex) searchBM25Locked(query string, sourceIDs []string) []Scored {
	expr := ftsMatchExpr(query)
	if expr == "" {
		return []Scored{}
	}
	clause, sArgs := sourceClause("d", sourceIDs)
	args := append([]any{expr}, sArgs...)
	rows, err := x.db.Query(
		`SELECT f.chunk_id, -bm25(chunks_fts) AS score
		 FROM chunks_fts f
		 JOIN chunks c ON c.id = f.chunk_id
		 JOIN docs d ON d.id = c.doc_id
		 WHERE chunks_fts MATCH ?`+clause+`
		 ORDER BY score DESC, d.seq ASC, c.ord ASC
		 LIMIT 60`,
		args...,
	)
	if err != nil {
		return []Scored{}
	}
	defer rows.Close()
	out := []Scored{}
	for rows.Next() {
		var s Scored
		if err := rows.Scan(&s.ID, &s.Score); err == nil {
			out = append(out, s)
		}
	}
	return out
}

func (x *KnowledgeIndex) searchVecLocked(qv []float32, embedModel string, sourceIDs []string) []Scored {
	var where strings.Builder
	where.WriteString("c.vec IS NOT NULL")
	var args []any
	if len(sourceIDs) > 0 {
		clause, sArgs := sourceClause("d", sourceIDs)
		where.WriteString(clause)
		args = append(args, sArgs...)
	}
	if embedModel != "" {
		where.WriteString(" AND d.embed_model = ?")
		args = append(args, embedModel)
	}
	rows, err := x.db.Query(
		`SELECT c.id, c.vec
		 FROM chunks c
		 JOIN docs d ON d.id = c.doc_id
		 WHERE `+where.String()+`
		 ORDER BY d.seq ASC, c.ord ASC`,
		args...,
	)
	if err != nil {
		return []Scored{}
	}
	defer rows.Close()

	scored := []Scored{}
	for rows.Next() {
		var id string
		var blob []byte
		if err := rows.Scan(&id, &blob); err == nil && len(blob) >= 4 {
			if sc := Cosine(qv, decodeVecBytes(blob)); sc > 0 {
				scored = append(scored, Scored{ID: id, Score: sc})
			}
		}
	}
	sort.SliceStable(scored, func(i, j int) bool { return scored[i].Score > scored[j].Score })
	if len(scored) > 60 {
		scored = scored[:60]
	}
	f := []Scored{}
	for _, s := range scored {
		if s.Score > 0.2 {
			f = append(f, s)
		}
	}
	return f
}

func (x *KnowledgeIndex) Search(query string, o SearchOpts) []Hit {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.closed || x.db == nil {
		return []Hit{}
	}
	limit := o.Limit
	if limit == 0 {
		limit = 8
	}
	maxPer := o.MaxPerDoc
	if maxPer == 0 {
		maxPer = 2
	}
	var sourceIDs []string
	if o.HasSources || o.SourceIDs != nil {
		if len(o.SourceIDs) == 0 {
			return []Hit{}
		}
		sourceIDs = o.SourceIDs
	}

	lists := [][]Scored{x.searchBM25Locked(query, sourceIDs)}
	if o.QueryVec != nil {
		lists = append(lists, x.searchVecLocked(o.QueryVec, o.EmbedModel, sourceIDs))
	}

	fused := lists[0]
	if len(lists) > 1 {
		fused = RRF(lists, 60)
	}
	if len(fused) == 0 {
		return []Hit{}
	}

	ph := make([]string, len(fused))
	args := make([]any, len(fused))
	for i, f := range fused {
		ph[i] = "?"
		args[i] = f.ID
	}
	rows, err := x.db.Query(
		`SELECT c.id, d.id, d.path, d.title, c.page, c.text
		 FROM chunks c
		 JOIN docs d ON d.id = c.doc_id
		 WHERE c.id IN (`+strings.Join(ph, ",")+`)`,
		args...,
	)
	if err != nil {
		return []Hit{}
	}
	defer rows.Close()
	byID := make(map[string]Hit, len(fused))
	for rows.Next() {
		var h Hit
		if err := rows.Scan(&h.ChunkID, &h.DocID, &h.Path, &h.Title, &h.Page, &h.Text); err == nil {
			byID[h.ChunkID] = h
		}
	}

	perDoc := map[string]int{}
	out := []Hit{}
	for _, f := range fused {
		h, ok := byID[f.ID]
		if !ok {
			continue
		}
		if perDoc[h.DocID] >= maxPer {
			continue
		}
		perDoc[h.DocID]++
		h.Score = f.Score
		out = append(out, h)
		if len(out) >= limit {
			break
		}
	}
	return out
}
