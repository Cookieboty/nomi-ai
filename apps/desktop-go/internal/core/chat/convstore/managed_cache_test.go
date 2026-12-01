package convstore

import (
	"encoding/json"
	"os"
	"testing"
)

func TestConversationMetaAndOverlayManagedCache(t *testing.T) {
	requireManagedDurability(t)
	dir := t.TempDir()
	s := New(dir)

	// 1. 普通会话元信息查询
	mustPut(t, s, `{"id":"api-1","name":"Normal API","projectId":"p1"}`, msgs(`{"id":"m1","role":"user","content":"hi"}`))
	raw, ok, err := s.ConversationMeta("api-1")
	if err != nil || !ok {
		t.Fatalf("ConversationMeta(api-1) = ok:%v err:%v", ok, err)
	}
	var metaObj map[string]any
	if err := json.Unmarshal(raw, &metaObj); err != nil || metaObj["projectId"] != "p1" {
		t.Fatalf("unexpected api meta: %s err=%v", raw, err)
	}

	// 不存在的会话
	if _, ok, err := s.ConversationMeta("missing"); err != nil || ok {
		t.Fatalf("expected missing=false, got ok=%v err=%v", ok, err)
	}

	// 2. 托管会话元信息查询及缓存命中
	mustPut(t, s, `{"id":"mg-1","name":"Managed One","projectId":"p2"}`, msgs(`{"id":"u1","role":"user","content":"first prompt"}`))
	if _, err := s.AdoptManaged("mg-1"); err != nil {
		t.Fatal(err)
	}

	st1, err := s.State()
	if err != nil {
		t.Fatal(err)
	}
	if st1.Counts["mg-1"] != 1 || st1.Previews["mg-1"] != "first prompt" {
		t.Fatalf("unexpected initial managed state: counts=%v previews=%v", st1.Counts, st1.Previews)
	}
	if len(s.managedCache) != 1 {
		t.Fatalf("expected managedCache size 1, got %d", len(s.managedCache))
	}

	// 再次读取 State 应命中缓存且结果一致
	st2, err := s.State()
	if err != nil {
		t.Fatal(err)
	}
	if st2.Counts["mg-1"] != 1 || st2.Previews["mg-1"] != "first prompt" {
		t.Fatalf("cached State mismatch: %+v", st2)
	}

	// 3. Commit / UpdateMeta 后缓存失效并反映新值
	lease, err := s.OpenManaged("mg-1")
	if err != nil {
		t.Fatal(err)
	}
	defer lease.Close()
	session, err := lease.Session()
	if err != nil {
		t.Fatal(err)
	}
	if err := session.Select(diskTarget(&diskFakeRuntime{})); err != nil {
		t.Fatal(err)
	}
	if err := lease.UpdateMeta(func(m map[string]any) bool {
		m["name"] = "Renamed Managed"
		return true
	}); err != nil {
		t.Fatal(err)
	}
	rawManaged, ok, err := s.ConversationMeta("mg-1")
	if err != nil || !ok {
		t.Fatalf("ConversationMeta(mg-1) failed: ok=%v err=%v", ok, err)
	}
	var mgMeta map[string]any
	if err := json.Unmarshal(rawManaged, &mgMeta); err != nil || mgMeta["name"] != "Renamed Managed" || mgMeta["runtimeBackend"] != "fake" {
		t.Fatalf("expected updated meta & runtimeBackend=fake, got %s err=%v", rawManaged, err)
	}

	// 4. 外部原子写入新文档后指纹变化，缓存自动刷新
	sOther := New(dir)
	d, err := sOther.ReadManaged("mg-1")
	if err != nil {
		t.Fatal(err)
	}
	d.Deleted = true
	d.Sequence++
	d.Checksum = documentSum(d)
	b, _ := json.Marshal(d)
	if err := atomicManaged(sOther.managedPath("mg-1"), b, defaultManagedIO()); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.ConversationMeta("mg-1"); err != nil || ok {
		t.Fatalf("expected deleted managed conversation hidden, got ok=%v err=%v", ok, err)
	}
	if _, err := os.Stat(s.managedPath("mg-1")); err != nil {
		t.Fatal(err)
	}
}
