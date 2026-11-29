package providers

// ProviderStore：内存态供应商选择与事件通知（当前配置由 gwstore 持久化，本存储仅作内存态占位与回调桥接）。

import (
	"sort"
	"sync"

	u "github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

// ProviderRoles：PROVIDER_ROLES
var ProviderRoles = []string{"chat", "agent-tools", "summary"}

// StoreOptions：ProviderStoreOptions
type StoreOptions struct {
	Cipher SecretCipher
	// OnCall：每次成功调用的明细（UsageCallEvent 形状）；panic 会被吞掉
	OnCall func(e any)
}

// Store：ProviderStore（纯内存空状态 + activeProviderId + 监听器）
type Store struct {
	mu               sync.Mutex
	opts             StoreOptions
	activeProviderID any
	listeners        map[int]func()
	nextL            int
}

func emptyUsage() *u.Obj {
	return u.NewObj("requests", 0.0, "errors", 0.0, "inputTokens", 0.0, "outputTokens", 0.0, "totalTokens", 0.0)
}

func strOrUndef(s string) any {
	if s == "" {
		return undef
	}
	return s
}

// NewStore：new ProviderStore(opts)
func NewStore(opts StoreOptions) *Store {
	if opts.Cipher == nil {
		opts.Cipher = PlaintextCipher
	}
	return &Store{
		opts:             opts,
		activeProviderID: undef,
		listeners:        map[int]func(){},
	}
}

// Encryption：store.encryption
func (s *Store) Encryption() string { return s.opts.Cipher.Kind() }

func (s *Store) snapshotListenersLocked() []func() {
	ids := make([]int, 0, len(s.listeners))
	for id := range s.listeners {
		ids = append(ids, id)
	}
	sort.Ints(ids)
	out := make([]func(), 0, len(ids))
	for _, id := range ids {
		out = append(out, s.listeners[id])
	}
	return out
}

func notify(ls []func()) {
	for _, l := range ls {
		func() {
			defer func() { _ = recover() }()
			l()
		}()
	}
}

// OnChange：onChange(listener) → unsubscribe
func (s *Store) OnChange(l func()) func() {
	s.mu.Lock()
	defer s.mu.Unlock()
	id := s.nextL
	s.nextL++
	s.listeners[id] = l
	return func() {
		s.mu.Lock()
		delete(s.listeners, id)
		s.mu.Unlock()
	}
}

// Has：has(id)
func (s *Store) Has(string) bool { return false }

// Providers：providers()（纯内存空存储，始终为空）
func (s *Store) Providers() []*u.Obj { return []*u.Obj{} }

// ActiveProviderID：activeProviderId()（undefined → u.Undefined）
func (s *Store) ActiveProviderID() any {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeProviderID
}

// Routes：{ ...data.routes }
func (s *Store) Routes() *u.Obj { return u.NewObj() }

// List：list()
func (s *Store) List() []any { return []any{} }

// Usage：usage 对象副本
func (s *Store) Usage() any { return u.NewObj() }

// SetActive：setActive(id | undefined, model?)；id 为 u.Undefined 表示回到环境变量默认
func (s *Store) SetActive(id any, _ any) error {
	if nullish(id) {
		id = undef
	}
	s.mu.Lock()
	s.activeProviderID = id
	ls := s.snapshotListenersLocked()
	s.mu.Unlock()
	notify(ls)
	return nil
}

// RecordCall：recordCall(e)；回调 panic 被吞掉
func (s *Store) RecordCall(e any) {
	if s.opts.OnCall == nil {
		return
	}
	defer func() { _ = recover() }()
	s.opts.OnCall(e)
}
