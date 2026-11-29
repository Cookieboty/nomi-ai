package usage

// 额度缓存——按账号身份隔离 + 分层降级 + 60 秒节流。
//
//   - 身份：非敏感指纹（见 quotaidentity）。指纹变了 = 换号，旧值立刻清掉；
//   - 降级：只有「暂时性失败」才保留旧值并标 stale；「认证失效类」清掉旧值；
//   - 节流：同一个来源两次真实拉取至少间隔 TTL（60 秒），期间直接返回 throttled；同时只会有一个进行中的拉取。
//
// 所有方法均线程安全；回调（onChange / load）均在锁外调用。

import (
	"sync"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
)

const QuotaTTLMs = 60_000

// AuthFailReason = 'not-signed-in' | 'expired' | 'denied' | 'custom-provider' | 'api-account'
type AuthFailReason = string

// TransientReason = 'timeout' | 'output-limit' | 'spawn-failed' | 'not-installed' | 'bad-output' | 'no-limits' | 'network' | 'unsupported'
type TransientReason = string

// FetchOutcome：Kind = 'ok' | 'transient' | 'auth'。
// ok：Reading + Identity（nil = undefined/null）；transient / auth：Reason。
type FetchOutcome struct {
	Kind     string
	Reading  *QuotaReading
	Identity *string
	Reason   string
}

// RefreshResult：State = 'ok' | 'throttled' | 'superseded' | 'transient'(Reason, Stale) | 'auth'(Reason)。
type RefreshResult struct {
	State  string
	Reason string
	Stale  bool
}

// ToObj：{ state } / { state, reason, stale } / { state, reason }。
func (r RefreshResult) ToObj() *util.Obj {
	o := util.NewObj("state", r.State)
	switch r.State {
	case "transient":
		o.Set("reason", r.Reason)
		o.Set("stale", r.Stale)
	case "auth":
		o.Set("reason", r.Reason)
	}
	return o
}

func (r RefreshResult) MarshalJSON() ([]byte, error) { return []byte(util.Stringify(r.ToObj())), nil }

// QuotaSnapshot = snapshot() 的返回值 { identity, value }。
type QuotaSnapshot struct {
	Identity *string
	Value    *QuotaReading
}

func (s QuotaSnapshot) ToObj() *util.Obj {
	var id any
	if s.Identity != nil {
		id = *s.Identity
	}
	return util.NewObj("identity", id, "value", s.Value.ToObj())
}

func (s QuotaSnapshot) MarshalJSON() ([]byte, error) { return []byte(util.Stringify(s.ToObj())), nil }

type quotaInflight struct {
	done chan struct{}
	res  RefreshResult
}

// IdentityQuotaCache = class IdentityQuotaCache。
type IdentityQuotaCache struct {
	mu            sync.Mutex
	identity      *string
	value         *QuotaReading
	stale         bool
	lastAttemptAt float64
	inflight      *quotaInflight
	// 代际：clear / 换号 / 认证失效都会 +1。拉取开始时捕获，返回时对不上就丢弃
	gen         int
	inflightGen int
	onChange    func()

	now   func() float64
	ttlMs float64
}

// NewIdentityQuotaCache：now 为 nil = Date.now；ttlMs <= 0 = 默认（QUOTA_TTL_MS）。
func NewIdentityQuotaCache(now func() float64, ttlMs float64) *IdentityQuotaCache {
	if now == nil {
		now = nowMs
	}
	if ttlMs == 0 {
		ttlMs = QuotaTTLMs
	}
	return &IdentityQuotaCache{now: now, ttlMs: ttlMs}
}

func (c *IdentityQuotaCache) SetOnChange(fn func()) {
	c.mu.Lock()
	c.onChange = fn
	c.mu.Unlock()
}

func callOnChange(fn func()) {
	if fn == nil {
		return
	}
	defer func() { _ = recover() }() // 落盘失败不影响内存里的值
	fn()
}

// Snapshot：落盘用（不含 stale 标记）；nil = null。
func (c *IdentityQuotaCache) Snapshot() *QuotaSnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.value == nil {
		return nil
	}
	return &QuotaSnapshot{Identity: cloneStr(c.identity), Value: c.value.Clone()}
}

func cloneStr(p *string) *string {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func truthyStr(p *string) bool { return p != nil && *p != "" }

// Restore：启动时恢复上一次的值；身份已知且不同（换了号）就不恢复。
func (c *IdentityQuotaCache) Restore(identity *string, value *QuotaReading) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	if truthyStr(c.identity) && truthyStr(identity) && *c.identity != *identity {
		return false
	}
	if truthyStr(identity) {
		c.identity = cloneStr(identity)
	}
	c.value = value.Clone()
	c.stale = false
	return true
}

// Get = { ...value, ...(stale ? { stale: true } : {}) }。
func (c *IdentityQuotaCache) Get() *QuotaReading {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.value == nil {
		return nil
	}
	r := c.value.Clone()
	if c.stale {
		r.Stale = true
	}
	return r
}

func (c *IdentityQuotaCache) IsStale() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.value != nil && c.stale
}

func (c *IdentityQuotaCache) CurrentIdentity() *string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return cloneStr(c.identity)
}

func (c *IdentityQuotaCache) Clear() {
	c.mu.Lock()
	c.gen++
	had := c.value != nil || truthyStr(c.identity)
	c.value = nil
	c.stale = false
	c.identity = nil
	// 用户清空之后立即刷新：不能被清空前那次拉取的 60 秒节流挡住（#45）
	c.lastAttemptAt = 0
	fn := c.onChange
	c.mu.Unlock()
	if had {
		callOnChange(fn)
	}
}

func (c *IdentityQuotaCache) observeIdentityLocked(fp *string) (switched, changed bool) {
	if !truthyStr(fp) {
		return false, false
	}
	if truthyStr(c.identity) && *c.identity != *fp {
		c.gen++
		c.value = nil
		c.stale = false
		c.identity = cloneStr(fp)
		c.lastAttemptAt = 0 // 新账号不受旧账号的节流限制
		return true, true
	}
	was := c.identity
	c.identity = cloneStr(fp)
	return false, was == nil || *was != *fp
}

// ObserveIdentity：已知身份变化时换号清旧值。
func (c *IdentityQuotaCache) ObserveIdentity(fp *string) bool {
	c.mu.Lock()
	switched, changed := c.observeIdentityLocked(fp)
	fn := c.onChange
	c.mu.Unlock()
	if changed {
		callOnChange(fn)
	}
	return switched
}

func (c *IdentityQuotaCache) retryInMsLocked() float64 {
	d := c.lastAttemptAt + c.ttlMs - c.now()
	if d > 0 {
		return d
	}
	return 0
}

// RetryInMs：距离下一次允许真实拉取还有多久（ms，0 = 现在就可以）。
func (c *IdentityQuotaCache) RetryInMs() float64 {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.retryInMsLocked()
}

// Refresh：load 里 panic / 返回 error = transient spawn-failed。
func (c *IdentityQuotaCache) Refresh(fp *string, load func() (FetchOutcome, error)) (RefreshResult, error) {
	c.ObserveIdentity(fp)
	c.mu.Lock()
	// 只复用同一代际的进行中拉取
	if c.inflight != nil && c.inflightGen == c.gen {
		inf := c.inflight
		c.mu.Unlock()
		<-inf.done
		return inf.res, nil
	}
	if c.retryInMsLocked() > 0 {
		c.mu.Unlock()
		return RefreshResult{State: "throttled"}, nil
	}
	c.lastAttemptAt = c.now()
	gen := c.gen
	inf := &quotaInflight{done: make(chan struct{})}
	c.inflight = inf
	c.inflightGen = gen
	c.mu.Unlock()

	var res RefreshResult
	var needChange bool
	var onCh func()
	defer func() {
		if needChange {
			callOnChange(onCh)
		}
		close(inf.done)
	}()

	out, err := callLoad(load)
	if err != nil {
		out = FetchOutcome{Kind: "transient", Reason: "spawn-failed"}
	}

	c.mu.Lock()
	if c.inflight == inf {
		c.inflight = nil
	}
	// 开始之后被清空 / 换号过：一律不再回写
	if gen != c.gen {
		res = RefreshResult{State: "superseded"}
	} else {
		switch out.Kind {
		case "ok":
			_, _ = c.observeIdentityLocked(out.Identity)
			c.value = out.Reading
			c.stale = false
			needChange = true
			onCh = c.onChange
			res = RefreshResult{State: "ok"}
		case "transient":
			if c.value != nil {
				c.stale = true
			}
			res = RefreshResult{State: "transient", Reason: out.Reason, Stale: c.value != nil}
		default:
			c.gen++
			c.value = nil
			c.stale = false
			c.identity = nil
			needChange = true
			onCh = c.onChange
			res = RefreshResult{State: "auth", Reason: out.Reason}
		}
	}
	inf.res = res
	c.mu.Unlock()
	return res, nil
}

func callLoad(load func() (FetchOutcome, error)) (out FetchOutcome, err error) {
	defer func() {
		if r := recover(); r != nil {
			out = FetchOutcome{}
			err = util.JSError{Message: "load threw"}
		}
	}()
	return load()
}
