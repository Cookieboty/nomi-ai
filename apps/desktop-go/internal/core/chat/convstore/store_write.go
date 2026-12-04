package convstore

import (
	"encoding/json"
	"errors"
	"os"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/utils"
)

// AppendInput 见 conversations.append
type AppendInput struct {
	ID       string
	Messages []json.RawMessage
	Meta     json.RawMessage // 可选：追加后的元信息
	Preview  *string
	Max      int
}

// Append 追加消息（不重写已有的）；超过 Max + 余量时整份重写、只留最后 Max 条
func (s *Store) Append(in AppendInput) error {
	if !ValidID(in.ID) {
		return ErrBadID
	}
	data, err := encodeLines(in.Messages)
	if err != nil {
		return err
	}
	var meta json.RawMessage
	if len(in.Meta) > 0 {
		if meta, _, err = normMeta(in.Meta, in.ID); err != nil {
			return err
		}
	}
	done, lockErr := s.lockStore()
	if lockErr != nil {
		return lockErr
	}
	defer done()
	if err := s.legacyWritable(in.ID); err != nil {
		return err
	}
	if err := s.load(); err != nil {
		return err
	}
	i, ok := s.pos[in.ID]
	if !ok {
		return ErrNotFound
	}
	path := s.msgPath(in.ID)
	if err := appendFile(path, data); err != nil {
		return err
	}
	// 消息已经落盘：之后的整理（裁掉最旧的、写预览 / 索引）失败也不报错——报错的话视图会重发这一批、
	// 追加成两份。内存里的索引已更新，下一次写入时一起落盘；条数读消息时以文件为准。
	e := &s.doc.Conversations[i]
	e.Count += len(in.Messages)
	if in.Max > 0 && e.Count > in.Max+trimSlack(in.Max) {
		if msgs, err := readLines(path); err == nil {
			if len(msgs) > in.Max {
				msgs = msgs[len(msgs)-in.Max:]
			}
			if b, err := encodeLines(msgs); err == nil && utils.WritePrivateFileAtomic(path, b) == nil {
				e.Count = len(msgs)
			}
		}
	}
	if meta != nil {
		e.Meta = meta
	}
	if s.setPreview(in.ID, in.Preview) {
		_ = s.writePreviews()
	}
	_ = s.writeIndex()
	return nil
}

// Replace 整份替换消息（原子写）
func (s *Store) Replace(id string, msgs []json.RawMessage, meta json.RawMessage, preview *string) error {
	if !ValidID(id) {
		return ErrBadID
	}
	data, err := encodeLines(msgs)
	if err != nil {
		return err
	}
	if len(meta) > 0 {
		if meta, _, err = normMeta(meta, id); err != nil {
			return err
		}
	}
	done, lockErr := s.lockStore()
	if lockErr != nil {
		return lockErr
	}
	defer done()
	if err := s.legacyWritable(id); err != nil {
		return err
	}
	if err := s.load(); err != nil {
		return err
	}
	i, ok := s.pos[id]
	if !ok {
		return ErrNotFound
	}
	if err := utils.WritePrivateFileAtomic(s.msgPath(id), data); err != nil {
		return err
	}
	s.doc.Conversations[i].Count = len(msgs)
	if len(meta) > 0 {
		s.doc.Conversations[i].Meta = meta
	}
	if s.setPreview(id, preview) {
		if err := s.writePreviews(); err != nil {
			return err
		}
	}
	return s.writeIndex()
}

// Put 新建会话（排在末尾）或更新元信息；msgs 非 nil 时整份替换消息。返回会话 id。
func (s *Store) Put(meta json.RawMessage, msgs []json.RawMessage, preview *string) (string, error) {
	meta, id, err := normMeta(meta, "")
	if err != nil {
		return "", err
	}
	var data []byte
	if msgs != nil {
		if data, err = encodeLines(msgs); err != nil {
			return "", err
		}
	}
	done, lockErr := s.lockStore()
	if lockErr != nil {
		return "", lockErr
	}
	defer done()
	if err := s.legacyWritable(id); err != nil {
		return "", err
	}
	if err := s.load(); err != nil {
		return "", err
	}
	i, exists := s.pos[id]
	// 新建：先写消息文件（哪怕是空的）再进索引
	if msgs != nil || !exists {
		if err := utils.WritePrivateFileAtomic(s.msgPath(id), data); err != nil {
			return "", err
		}
	}
	if exists {
		s.doc.Conversations[i].Meta = meta
		if msgs != nil {
			s.doc.Conversations[i].Count = len(msgs)
		}
	} else {
		s.pos[id] = len(s.doc.Conversations)
		s.doc.Conversations = append(s.doc.Conversations, entry{Meta: meta, Count: len(msgs)})
	}
	if s.setPreview(id, preview) {
		if err := s.writePreviews(); err != nil {
			return "", err
		}
	}
	return id, s.writeIndex()
}

// Delete 删除会话：先改索引再删消息文件。索引写失败时内存回滚，重试会把整个删除重做一遍
// （不会因为内存里已经没有这个 id 就报成功）；不在索引里时只补删残留的消息文件
// （上一次索引写成了、删消息文件失败的重试）。
func (s *Store) Delete(id string) error {
	if !ValidID(id) {
		return ErrBadID
	}
	done, lockErr := s.lockStore()
	if lockErr != nil {
		return lockErr
	}
	defer done()
	if err := s.legacyWritable(id); err != nil {
		return err
	}
	if err := s.load(); err != nil {
		return err
	}
	i, ok := s.pos[id]
	if !ok {
		if err := os.Remove(s.msgPath(id)); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	prev := s.doc
	// 新切片：不和 prev 共用底层数组，回滚时 prev 还是原样
	s.doc.Conversations = append(append(make([]entry, 0, len(prev.Conversations)-1), prev.Conversations[:i]...), prev.Conversations[i+1:]...)
	if s.doc.Current == id {
		s.doc.Current = ""
	}
	if s.doc.LastNomi == id {
		s.doc.LastNomi = ""
	}
	if err := s.writeIndex(); err != nil {
		s.doc = prev
		return err
	}
	s.reindex()
	if _, ok := s.previews[id]; ok {
		delete(s.previews, id)
		_ = s.writePreviews()
	}
	if err := os.Remove(s.msgPath(id)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

func (s *Store) reindex() {
	s.pos = make(map[string]int, len(s.doc.Conversations))
	for i, e := range s.doc.Conversations {
		s.pos[metaID(e.Meta)] = i
	}
}

// Pointer 的三种值：nil = 不变，"" = 清空，其余 = 设成它
type Pointer = *string

// SetPointers 改当前会话 / 最近的 Nomi 会话（指向的会话由视图保证存在；这里只校验 id 形状）
func (s *Store) SetPointers(current, lastNomi Pointer) error {
	for _, p := range []Pointer{current, lastNomi} {
		if p != nil && *p != "" && !ValidID(*p) {
			return ErrBadID
		}
	}
	done, lockErr := s.lockStore()
	if lockErr != nil {
		return lockErr
	}
	defer done()
	if err := s.load(); err != nil {
		return err
	}
	prev := s.doc
	changed := false
	if current != nil && *current != s.doc.Current {
		s.doc.Current, changed = *current, true
	}
	if lastNomi != nil && *lastNomi != s.doc.LastNomi {
		s.doc.LastNomi, changed = *lastNomi, true
	}
	if !changed {
		return nil
	}
	if err := s.writeIndex(); err != nil {
		// 回滚：重试同样的指针时还会再写，而不是因为内存里已经是这个值就报成功
		s.doc.Current, s.doc.LastNomi = prev.Current, prev.LastNomi
		return err
	}
	return nil
}

// ImportInput 见 conversations.import
type ImportInput struct {
	Meta     json.RawMessage
	Messages []json.RawMessage
	Preview  *string
	First    bool
	Final    bool
}

// Import 导入一个旧会话：消息先写进 messages/<id>.jsonl.import（First 时清空），Final 时改名成正式文件
// 并进索引。索引里已有这个 id 时丢掉暂存、不覆盖（返回 false）。中途中断留下的暂存下次 First 时清掉。
func (s *Store) Import(in ImportInput) (bool, error) {
	meta, id, err := normMeta(in.Meta, "")
	if err != nil {
		return false, err
	}
	data, err := encodeLines(in.Messages)
	if err != nil {
		return false, err
	}
	done, lockErr := s.lockStore()
	if lockErr != nil {
		return false, lockErr
	}
	defer done()
	if err := s.legacyWritable(id); err != nil {
		return false, err
	}
	if err := s.load(); err != nil {
		return false, err
	}
	staging := s.msgPath(id) + importSuffix
	if _, exists := s.pos[id]; exists {
		_ = os.Remove(staging)
		return false, nil
	}
	if in.First {
		if err := utils.WritePrivateFileAtomic(staging, data); err != nil {
			return false, err
		}
	} else if err := appendFile(staging, data); err != nil {
		return false, err
	}
	if !in.Final {
		return false, nil
	}
	count := 0
	if msgs, err := readLines(staging); err == nil {
		count = len(msgs)
	} else {
		return false, err
	}
	if err := os.Rename(staging, s.msgPath(id)); err != nil {
		return false, err
	}
	s.pos[id] = len(s.doc.Conversations)
	s.doc.Conversations = append(s.doc.Conversations, entry{Meta: meta, Count: count})
	if s.setPreview(id, in.Preview) {
		if err := s.writePreviews(); err != nil {
			return false, err
		}
	}
	return true, s.writeIndex()
}

// MarkMigrated 记下已从视图旧的 localStorage 导入（count = 核对过的会话数）
func (s *Store) MarkMigrated(count int) error {
	done, lockErr := s.lockStore()
	if lockErr != nil {
		return lockErr
	}
	defer done()
	if err := s.load(); err != nil {
		return err
	}
	s.doc.Migrated = &migratedMark{At: s.now().UnixMilli(), Count: count}
	// 另一份标记先写：索引坏了重建时还认得出已导入过
	if err := s.writeMigratedMark(); err != nil {
		return err
	}
	return s.writeIndex()
}

// Root：会话目录（数据导出整份打包）
func (s *Store) Root() string { return s.dir }

// RewriteMetas：逐个会话的元信息过一遍 fn（解析成 map）；fn 返回 true = 改过，写回索引。
// 一次性迁移用（如工作区目录 → projectId）。返回改了几个
func (s *Store) RewriteMetas(fn func(meta map[string]any) bool) (int, error) {
	done, err := s.lockStore()
	if err != nil {
		return 0, err
	}
	defer done()
	if err := s.load(); err != nil {
		return 0, err
	}
	n := 0
	old := make([]json.RawMessage, len(s.doc.Conversations))
	for i, e := range s.doc.Conversations {
		old[i] = e.Meta
		if err := s.legacyWritable(metaID(e.Meta)); err != nil {
			if errors.Is(err, ErrManaged) {
				continue
			}
			return 0, err
		}
		var m map[string]any
		if json.Unmarshal(e.Meta, &m) != nil || m == nil {
			continue
		}
		if !fn(m) {
			continue
		}
		b, err := json.Marshal(m)
		if err != nil {
			continue
		}
		s.doc.Conversations[i].Meta = b
		n++
	}
	if n == 0 {
		return 0, nil
	}
	if err := s.writeIndex(); err != nil {
		for i := range s.doc.Conversations {
			s.doc.Conversations[i].Meta = old[i]
		}
		return 0, err
	}
	return n, nil
}
