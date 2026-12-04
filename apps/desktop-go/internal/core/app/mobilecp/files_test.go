package mobilecp

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCleanFileName(t *testing.T) {
	t.Parallel()
	ok := map[string]string{
		"notes.txt":                       "notes.txt",
		"  照片.PNG  ":                      "照片.PNG",
		"a":                               "a",
		strings.Repeat("n", 200) + ".txt": strings.Repeat("n", 176) + ".txt",
	}
	for in, want := range ok {
		got, err := CleanFileName(in)
		if err != nil || got != want {
			t.Fatalf("CleanFileName(%q) = %q %v, want %q", in, got, err, want)
		}
	}
	for _, in := range []string{"", ".", "..", "...", "/", "a/b", `a\b`, "../etc/passwd", "foo\x00.jpg"} {
		if _, err := CleanFileName(in); err == nil {
			t.Fatalf("CleanFileName(%q) should fail", in)
		}
	}
}

func TestFileMaxBytesIs25MiB(t *testing.T) {
	if FileMaxBytes != 26_214_400 {
		t.Fatalf("FileMaxBytes = %d, want 26214400", FileMaxBytes)
	}
}

func pairToken(t *testing.T, s *Service) string {
	t.Helper()
	if s.Addr() == "" {
		startService(t, s)
	}
	url, _, _, err := s.PairingLink()
	if err != nil {
		t.Fatal(err)
	}
	return pair(t, s, pairingSecretFromURL(t, url)).Token
}

func TestFilesPutThenListAndGet(t *testing.T) {
	s, _ := newTestService(t, true)
	token := pairToken(t, s)
	c, status := dial(t, s, token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial %d", status)
	}
	body := []byte("hello from the phone")
	sum := sha256.Sum256(body)
	raw, code := call(t, c, "1", "files.put.start", map[string]any{"name": "hello.txt", "size": len(body)})
	if code != "" {
		t.Fatalf("start: %s", code)
	}
	var started struct {
		ID string `json:"id"`
	}
	if err := json.Unmarshal(raw, &started); err != nil || started.ID == "" {
		t.Fatalf("start result %s", raw)
	}
	_, code = call(t, c, "2", "files.put.chunk", map[string]any{
		"id": started.ID, "offset": 0, "data": base64.StdEncoding.EncodeToString(body),
	})
	if code != "" {
		t.Fatalf("chunk: %s", code)
	}
	raw, code = call(t, c, "3", "files.put.finish", map[string]any{"id": started.ID, "sha256": hex.EncodeToString(sum[:])})
	if code != "" {
		t.Fatalf("finish: %s %s", code, raw)
	}
	dest := filepath.Join(s.files.fromPhone(), "hello.txt")
	got, err := os.ReadFile(dest)
	if err != nil || string(got) != string(body) {
		t.Fatalf("saved file = %q err=%v", got, err)
	}

	// 电脑「发给手机」：把刚收到的文件拷过去，再按块取回
	if err := os.MkdirAll(s.files.toPhone(), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(s.files.toPhone(), "hello.txt"), body, 0o644); err != nil {
		t.Fatal(err)
	}
	raw, code = call(t, c, "4", "files.list", nil)
	if code != "" {
		t.Fatalf("list: %s", code)
	}
	if !strings.Contains(string(raw), "hello.txt") {
		t.Fatalf("list missing file: %s", raw)
	}
	raw, code = call(t, c, "5", "files.get.chunk", map[string]any{"id": "hello.txt", "offset": 0, "length": FileMaxChunk})
	if code != "" {
		t.Fatalf("get: %s", code)
	}
	var chunk struct {
		Data string `json:"data"`
		Done bool   `json:"done"`
		Size int64  `json:"size"`
	}
	if err := json.Unmarshal(raw, &chunk); err != nil || !chunk.Done || chunk.Size != int64(len(body)) {
		t.Fatalf("get result %s err=%v", raw, err)
	}
	out, _ := base64.StdEncoding.DecodeString(chunk.Data)
	if string(out) != string(body) {
		t.Fatalf("downloaded %q", out)
	}
}

func TestFilesRejectsOversizeAndTraversal(t *testing.T) {
	s, _ := newTestService(t, true)
	token := pairToken(t, s)
	c, status := dial(t, s, token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial %d", status)
	}
	if _, code := call(t, c, "1", "files.put.start", map[string]any{"name": "big.bin", "size": FileMaxBytes + 1}); code != CodeBadInput {
		t.Fatalf("oversize start: %q, want BAD_INPUT", code)
	}
	if _, code := call(t, c, "2", "files.put.start", map[string]any{"name": "../etc/passwd", "size": 4}); code != CodeBadInput {
		t.Fatalf("traversal start: %q, want BAD_INPUT", code)
	}
	// 声明很小，块却更大：不能悄悄截断，应报错且不落盘
	raw, code := call(t, c, "3", "files.put.start", map[string]any{"name": "tiny.txt", "size": 4})
	if code != "" {
		t.Fatalf("start: %s", code)
	}
	var started struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &started)
	chunk := base64.StdEncoding.EncodeToString([]byte("this is far too long"))
	if _, code := call(t, c, "4", "files.put.chunk", map[string]any{"id": started.ID, "offset": 0, "data": chunk}); code != CodeBadInput {
		t.Fatalf("oversize chunk: %q", code)
	}
	if _, err := os.Stat(filepath.Join(s.files.fromPhone(), "tiny.txt")); !os.IsNotExist(err) {
		t.Fatal("oversize transfer must not leave a delivered file")
	}

	if _, code := call(t, c, "5", "files.get.chunk", map[string]any{"id": "../secret", "offset": 0}); code != CodeBadInput && code != CodeForbidden && code != CodeNotFound {
		t.Fatalf("get traversal: %q", code)
	}
}

func TestFilesUnauthenticatedForbidden(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	c, status := dial(t, s, "", "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial %d", status)
	}
	if _, code := call(t, c, "1", "files.info", nil); code != CodeUnauthorized {
		t.Fatalf("files.info without token = %q, want UNAUTHORIZED", code)
	}
	if _, code := call(t, c, "2", "files.list", nil); code != CodeUnauthorized {
		t.Fatalf("files.list without token = %q, want UNAUTHORIZED", code)
	}
}

func TestFilesChecksumAndCancel(t *testing.T) {
	s, _ := newTestService(t, true)
	token := pairToken(t, s)
	c, status := dial(t, s, token, "")
	if status != http.StatusSwitchingProtocols {
		t.Fatalf("dial %d", status)
	}
	body := []byte("abc")
	raw, code := call(t, c, "1", "files.put.start", map[string]any{"name": "a.txt", "size": len(body)})
	if code != "" {
		t.Fatal(code)
	}
	var started struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(raw, &started)
	_, _ = call(t, c, "2", "files.put.chunk", map[string]any{
		"id": started.ID, "offset": 0, "data": base64.StdEncoding.EncodeToString(body),
	})
	if _, code := call(t, c, "3", "files.put.finish", map[string]any{"id": started.ID, "sha256": "00"}); code != CodeBadInput {
		t.Fatalf("bad checksum: %q", code)
	}
	if _, err := os.Stat(filepath.Join(s.files.fromPhone(), "a.txt")); !os.IsNotExist(err) {
		t.Fatal("bad checksum must not deliver the file")
	}

	raw, code = call(t, c, "4", "files.put.start", map[string]any{"name": "b.txt", "size": 3})
	if code != "" {
		t.Fatal(code)
	}
	_ = json.Unmarshal(raw, &started)
	if _, code := call(t, c, "5", "files.put.cancel", map[string]any{"id": started.ID}); code != "" {
		t.Fatalf("cancel: %s", code)
	}
	if _, code := call(t, c, "6", "files.put.finish", map[string]any{"id": started.ID}); code != CodeNotFound {
		t.Fatalf("finish after cancel: %q", code)
	}
}

func TestFilesInfoInState(t *testing.T) {
	s, _ := newTestService(t, true)
	startService(t, s)
	st := s.State()
	if st.FileTransfer.MaxBytes != FileMaxBytes || !strings.Contains(st.FileTransfer.FromPhone, "From Phone") || !strings.Contains(st.FileTransfer.ToPhone, "To Phone") {
		t.Fatalf("fileTransfer = %+v", st.FileTransfer)
	}
}
