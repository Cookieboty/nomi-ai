package mobilecp

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/hostports"
)

// FileMaxBytes：单文件上限，与桌面图片 / 语音附件同一档（25 MiB = 26,214,400 字节）。
// 超过就明确报错，不截断、不静默丢弃多出来的字节。
const FileMaxBytes = 25 * 1024 * 1024

// FileMaxChunk：单块原始字节上限。base64 后仍远小于 maxFrameBytes（256 KiB）。
const FileMaxChunk = 64 * 1024

const (
	fileFromPhoneDir  = "From Phone"
	fileToPhoneDir    = "To Phone"
	fileIncomingDir   = ".incoming"
	fileMaxName       = 180
	maxUploadsPerConn = 4
)

// FileTransferState：设置页 / 状态里展示的落盘位置与上限。没有文件内容、没有临时路径。
type FileTransferState struct {
	FromPhone string `json:"fromPhone"`
	ToPhone   string `json:"toPhone"`
	MaxBytes  int64  `json:"maxBytes"`
}

type fileEntry struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"` // 毫秒
}

type incomingPut struct {
	id   string
	name string
	tmp  string
	size int64
	got  int64
	sum  hash.Hash
	f    *os.File
	conn *conn
}

type fileStore struct {
	mu      sync.Mutex
	root    string // 空 = 用默认「文档/Nomi Mobile」
	rootFn  func() string
	puts    map[string]*incomingPut
}

func newFileStore(root string, rootFn func() string) *fileStore {
	if rootFn == nil {
		rootFn = defaultFileRoot
	}
	return &fileStore{root: root, rootFn: rootFn, puts: map[string]*incomingPut{}}
}

func defaultFileRoot() string {
	return filepath.Join(hostports.Documents(), "Nomi Mobile")
}

func (f *fileStore) base() string {
	if f.root != "" {
		return f.root
	}
	return f.rootFn()
}

func (f *fileStore) fromPhone() string { return filepath.Join(f.base(), fileFromPhoneDir) }
func (f *fileStore) toPhone() string   { return filepath.Join(f.base(), fileToPhoneDir) }

func (f *fileStore) state() FileTransferState {
	return FileTransferState{FromPhone: f.fromPhone(), ToPhone: f.toPhone(), MaxBytes: FileMaxBytes}
}

func (f *fileStore) ensure() error {
	for _, d := range []string{f.fromPhone(), f.toPhone(), filepath.Join(f.fromPhone(), fileIncomingDir)} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return err
		}
	}
	return nil
}

// CleanFileName：只保留文件名本身，拒绝路径分隔、穿越与空名。测试向量与 Dart 端一致。
func CleanFileName(raw string) (string, error) {
	s := strings.TrimSpace(raw)
	s = strings.ReplaceAll(s, "\\", "/")
	if s == "" || strings.Contains(s, "/") || strings.Contains(s, "\x00") || !utf8.ValidString(s) {
		return "", errCode(CodeBadInput, "file name is invalid")
	}
	if s == "." || s == ".." || strings.HasPrefix(s, ".") && strings.Trim(s, ".") == "" {
		return "", errCode(CodeBadInput, "file name is invalid")
	}
	var b strings.Builder
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			continue
		}
		b.WriteRune(r)
	}
	s = strings.TrimSpace(b.String())
	if s == "" || s == "." || s == ".." {
		return "", errCode(CodeBadInput, "file name is invalid")
	}
	if len(s) > fileMaxName {
		ext := filepath.Ext(s)
		if len(ext) >= fileMaxName {
			s = clipUTF8Bytes(s, fileMaxName)
		} else {
			s = strings.TrimSpace(clipUTF8Bytes(s, fileMaxName-len(ext))) + ext
		}
		if s == "" || s == "." || s == ".." {
			return "", errCode(CodeBadInput, "file name is invalid")
		}
	}
	return s, nil
}

func clipUTF8Bytes(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	if maxBytes <= 0 {
		return ""
	}
	i := maxBytes
	for i > 0 && !utf8.RuneStart(s[i]) {
		i--
	}
	return s[:i]
}

func (f *fileStore) resolveUnder(root, name string) (string, error) {
	clean, err := CleanFileName(name)
	if err != nil {
		return "", err
	}
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return "", errCode(CodeInternal, "file folder is not available")
	}
	dest := filepath.Join(absRoot, clean)
	rel, err := filepath.Rel(absRoot, dest)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) {
		return "", errCode(CodeForbidden, "file path is not allowed")
	}
	return dest, nil
}

func uniquePath(path string) string {
	if _, err := os.Stat(path); err != nil {
		return path
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for i := 1; i < 1000; i++ {
		cand := base + " (" + itoa10(i) + ")" + ext
		if _, err := os.Stat(cand); err != nil {
			return cand
		}
	}
	return base + "-" + newFileID() + ext
}

func itoa10(n int) string {
	if n == 0 {
		return "0"
	}
	var b [16]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func newFileID() string {
	var b [8]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func (f *fileStore) startPut(c *conn, name string, size int64) (string, error) {
	if size < 0 {
		return "", errCode(CodeBadInput, "file size is invalid")
	}
	if size > FileMaxBytes {
		return "", errCode(CodeBadInput, "file is larger than 25 MiB")
	}
	clean, err := CleanFileName(name)
	if err != nil {
		return "", err
	}
	if err := f.ensure(); err != nil {
		return "", errCode(CodeInternal, "file folder is not available")
	}
	id := newFileID()
	tmp := filepath.Join(f.fromPhone(), fileIncomingDir, id+".part")
	file, err := os.OpenFile(tmp, os.O_CREATE|os.O_RDWR|os.O_EXCL, 0o644)
	if err != nil {
		return "", errCode(CodeInternal, "could not start the transfer")
	}
	p := &incomingPut{id: id, name: clean, tmp: tmp, size: size, sum: sha256.New(), f: file, conn: c}
	f.mu.Lock()
	active := 0
	if c != nil {
		for _, cur := range f.puts {
			if cur.conn == c {
				active++
			}
		}
	}
	if c != nil && active >= maxUploadsPerConn {
		f.mu.Unlock()
		_ = file.Close()
		_ = os.Remove(tmp)
		return "", errCode(CodeForbidden, "too many active uploads")
	}
	f.puts[id] = p
	f.mu.Unlock()
	return id, nil
}

func (f *fileStore) getPut(id string, c *conn) (*incomingPut, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	p := f.puts[id]
	if p == nil {
		return nil, errCode(CodeNotFound, "transfer not found")
	}
	if p.conn != c {
		return nil, errCode(CodeForbidden, "transfer belongs to another connection")
	}
	return p, nil
}

func (f *fileStore) writeChunk(c *conn, id string, offset int64, data []byte) (int64, error) {
	if int64(len(data)) > FileMaxChunk {
		return 0, errCode(CodeBadInput, "chunk is too large")
	}
	p, err := f.getPut(id, c)
	if err != nil {
		return 0, err
	}
	if offset != p.got {
		return 0, errCode(CodeBadInput, "chunks must be sent in order")
	}
	if p.got+int64(len(data)) > p.size || p.got+int64(len(data)) > FileMaxBytes {
		return 0, errCode(CodeBadInput, "file is larger than 25 MiB")
	}
	n, err := p.f.Write(data)
	if err != nil {
		return 0, errCode(CodeInternal, "could not write the file")
	}
	_, _ = p.sum.Write(data[:n])
	p.got += int64(n)
	return p.got, nil
}

func (f *fileStore) finishPut(c *conn, id, wantHex string) (fileEntry, string, error) {
	p, err := f.getPut(id, c)
	if err != nil {
		return fileEntry{}, "", err
	}
	if p.got != p.size {
		f.abort(id)
		return fileEntry{}, "", errCode(CodeBadInput, "file is incomplete")
	}
	sum := hex.EncodeToString(p.sum.Sum(nil))
	if wantHex != "" && !strings.EqualFold(wantHex, sum) {
		f.abort(id)
		return fileEntry{}, "", errCode(CodeBadInput, "file checksum does not match")
	}
	_ = p.f.Close()
	p.f = nil
	baseDest, err := f.resolveUnder(f.fromPhone(), p.name)
	if err != nil {
		f.abort(id)
		return fileEntry{}, "", err
	}
	// 锁内分配唯一目标名并优先使用 os.Link 原子落盘，防止并发同名互相覆盖
	f.mu.Lock()
	var dest string
	var moveErr error
	for tries := 0; tries < 1000; tries++ {
		dest = uniquePath(baseDest)
		moveErr = os.Link(p.tmp, dest)
		if moveErr == nil {
			_ = os.Remove(p.tmp)
			break
		}
		if errors.Is(moveErr, os.ErrExist) {
			continue
		}
		// 底层文件系统不支持硬链接（如部分虚拟盘）时退回锁内 Rename / copyFile
		if rerr := os.Rename(p.tmp, dest); rerr == nil {
			moveErr = nil
			break
		}
		if cerr := copyFile(p.tmp, dest); cerr == nil {
			_ = os.Remove(p.tmp)
			moveErr = nil
			break
		}
		break
	}
	if moveErr == nil {
		delete(f.puts, id)
	}
	f.mu.Unlock()
	if moveErr != nil {
		f.abort(id)
		return fileEntry{}, "", errCode(CodeInternal, "could not save the file")
	}
	st, err := os.Stat(dest)
	mtime := time.Now().UnixMilli()
	size := p.size
	if err == nil {
		mtime = st.ModTime().UnixMilli()
		size = st.Size()
	}
	return fileEntry{ID: filepath.Base(dest), Name: filepath.Base(dest), Size: size, Mtime: mtime}, dest, nil
}

func copyFile(src, dest string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dest, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	defer out.Close()
	if _, err := io.Copy(out, in); err != nil {
		_ = os.Remove(dest)
		return err
	}
	return out.Close()
}

func (f *fileStore) abort(id string) {
	f.mu.Lock()
	p := f.puts[id]
	delete(f.puts, id)
	f.mu.Unlock()
	if p == nil {
		return
	}
	if p.f != nil {
		_ = p.f.Close()
	}
	_ = os.Remove(p.tmp)
}

func (f *fileStore) abortConn(c *conn) {
	var ids []string
	f.mu.Lock()
	for id, p := range f.puts {
		if p.conn == c {
			ids = append(ids, id)
		}
	}
	f.mu.Unlock()
	for _, id := range ids {
		f.abort(id)
	}
}

func (f *fileStore) listToPhone() ([]fileEntry, error) {
	if err := f.ensure(); err != nil {
		return nil, errCode(CodeInternal, "file folder is not available")
	}
	ents, err := os.ReadDir(f.toPhone())
	if err != nil {
		return nil, errCode(CodeInternal, "file folder is not available")
	}
	out := make([]fileEntry, 0, len(ents))
	for _, e := range ents {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		if _, err := CleanFileName(e.Name()); err != nil {
			continue
		}
		info, err := e.Info()
		if err != nil || !info.Mode().IsRegular() {
			continue
		}
		out = append(out, fileEntry{
			ID:    e.Name(),
			Name:  e.Name(),
			Size:  info.Size(),
			Mtime: info.ModTime().UnixMilli(),
		})
	}
	return out, nil
}

func (f *fileStore) openGet(id string) (fileEntry, *os.File, error) {
	dest, err := f.resolveUnder(f.toPhone(), id)
	if err != nil {
		return fileEntry{}, nil, err
	}
	// 必须仍落在 To Phone 里，且是普通文件
	info, err := os.Lstat(dest)
	if err != nil {
		return fileEntry{}, nil, errCode(CodeNotFound, "file not found")
	}
	if !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return fileEntry{}, nil, errCode(CodeForbidden, "file path is not allowed")
	}
	if info.Size() > FileMaxBytes {
		return fileEntry{}, nil, errCode(CodeBadInput, "file is larger than 25 MiB")
	}
	file, err := os.Open(dest)
	if err != nil {
		return fileEntry{}, nil, errCode(CodeNotFound, "file not found")
	}
	return fileEntry{ID: filepath.Base(dest), Name: filepath.Base(dest), Size: info.Size(), Mtime: info.ModTime().UnixMilli()}, file, nil
}

func (f *fileStore) readChunk(id string, offset, length int64) (fileEntry, []byte, bool, error) {
	if length <= 0 || length > FileMaxChunk {
		length = FileMaxChunk
	}
	if offset < 0 {
		return fileEntry{}, nil, false, errCode(CodeBadInput, "offset is invalid")
	}
	meta, file, err := f.openGet(id)
	if err != nil {
		return fileEntry{}, nil, false, err
	}
	defer file.Close()
	if offset > meta.Size {
		return fileEntry{}, nil, false, errCode(CodeBadInput, "offset is invalid")
	}
	if _, err := file.Seek(offset, io.SeekStart); err != nil {
		return fileEntry{}, nil, false, errCode(CodeInternal, "could not read the file")
	}
	buf := make([]byte, length)
	n, err := io.ReadFull(file, buf)
	if err == io.EOF || err == io.ErrUnexpectedEOF {
		buf = buf[:n]
		err = nil
	}
	if err != nil {
		return fileEntry{}, nil, false, errCode(CodeInternal, "could not read the file")
	}
	done := offset+int64(len(buf)) >= meta.Size
	return meta, buf, done, nil
}

type filesPutStartParams struct {
	Name string `json:"name"`
	Size *int64 `json:"size"`
	Mime string `json:"mime,omitempty"`
}

type filesPutChunkParams struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
	Data   string `json:"data"` // standard base64
}

type filesPutFinishParams struct {
	ID     string `json:"id"`
	SHA256 string `json:"sha256,omitempty"`
}

type filesIDParams struct {
	ID string `json:"id"`
}

type filesGetChunkParams struct {
	ID     string `json:"id"`
	Offset int64  `json:"offset"`
	Length int64  `json:"length,omitempty"`
}

func (s *Service) filesInfo() map[string]any {
	st := s.files.state()
	return map[string]any{
		"fromPhone": st.FromPhone,
		"toPhone":   st.ToPhone,
		"maxBytes":  st.MaxBytes,
		"maxChunk":  FileMaxChunk,
	}
}

func (s *Service) filesPutStart(c *conn, params json.RawMessage) (any, error) {
	var in filesPutStartParams
	if len(params) == 0 || json.Unmarshal(params, &in) != nil || in.Name == "" || in.Size == nil {
		return nil, errCode(CodeBadInput, "file name and size are required")
	}
	id, err := s.files.startPut(c, in.Name, *in.Size)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "maxChunk": FileMaxChunk}, nil
}

func (s *Service) filesPutChunk(c *conn, params json.RawMessage) (any, error) {
	var in filesPutChunkParams
	if len(params) == 0 || json.Unmarshal(params, &in) != nil || in.ID == "" {
		return nil, errCode(CodeBadInput, "transfer id is required")
	}
	raw, err := decodeChunk(in.Data)
	if err != nil {
		return nil, err
	}
	got, err := s.files.writeChunk(c, in.ID, in.Offset, raw)
	if err != nil {
		return nil, err
	}
	return map[string]any{"received": got}, nil
}

func decodeChunk(data string) ([]byte, error) {
	if data == "" {
		return []byte{}, nil
	}
	raw, err := base64.StdEncoding.DecodeString(data)
	if err != nil {
		// 也接受 raw URL（无填充），避免客户端实现差异
		raw, err = base64.RawURLEncoding.DecodeString(data)
	}
	if err != nil {
		return nil, errCode(CodeBadInput, "chunk data must be base64")
	}
	return raw, nil
}

func (s *Service) filesPutFinish(c *conn, params json.RawMessage) (any, error) {
	var in filesPutFinishParams
	if len(params) == 0 || json.Unmarshal(params, &in) != nil || in.ID == "" {
		return nil, errCode(CodeBadInput, "transfer id is required")
	}
	ent, _, err := s.files.finishPut(c, in.ID, in.SHA256)
	if err != nil {
		return nil, err
	}
	return map[string]any{"id": ent.ID, "name": ent.Name, "size": ent.Size, "mtime": ent.Mtime}, nil
}

func (s *Service) filesPutCancel(c *conn, params json.RawMessage) (any, error) {
	var in filesIDParams
	if len(params) == 0 || json.Unmarshal(params, &in) != nil || in.ID == "" {
		return nil, errCode(CodeBadInput, "transfer id is required")
	}
	if _, err := s.files.getPut(in.ID, c); err != nil {
		return nil, err
	}
	s.files.abort(in.ID)
	return map[string]any{"ok": true}, nil
}

func (s *Service) filesList() (any, error) {
	list, err := s.files.listToPhone()
	if err != nil {
		return nil, err
	}
	if list == nil {
		list = []fileEntry{}
	}
	return map[string]any{"files": list, "toPhone": s.files.toPhone(), "fromPhone": s.files.fromPhone(), "maxBytes": FileMaxBytes}, nil
}

func (s *Service) filesGetChunk(params json.RawMessage) (any, error) {
	var in filesGetChunkParams
	if len(params) == 0 || json.Unmarshal(params, &in) != nil || in.ID == "" {
		return nil, errCode(CodeBadInput, "file id is required")
	}
	meta, data, done, err := s.files.readChunk(in.ID, in.Offset, in.Length)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"id":     meta.ID,
		"name":   meta.Name,
		"size":   meta.Size,
		"offset": in.Offset,
		"data":   base64.StdEncoding.EncodeToString(data),
		"done":   done,
	}, nil
}
