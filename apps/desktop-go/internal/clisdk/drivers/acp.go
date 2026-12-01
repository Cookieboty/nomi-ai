package drivers

import (
	"errors"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/clisdk/rpc"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/jsutil"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/secretredact"
)

const AcpPromptIdleMs = 10 * 60_000

var _ = time.Millisecond

// AcpDriverOptions：ACP 驱动选项。
type AcpDriverOptions struct {
	Child              clisdk.ChildLike
	PermissionIDPrefix *string
	PromptIdleMs       *int
	RPC                rpc.ConnectionOptions
	Kill               clisdk.KillFn
	Mapper             func() AcpMapper
	ClientCapabilities Json
	NewID              func() string
	// SteerMethod：一轮进行中插入用户消息的扩展方法（ACP 本身没有），参数 {sessionId, text}。
	// 空串 = 不支持（如新的 session/prompt 会中止当前这一轮）。
	SteerMethod string
	// ClientInfo：initialize 握手声明的客户端标识（可选；由插件显式指定）。
	ClientInfo Json
	// DisableElicitation：不向 ACP 对端广告 form elicitation（托管只读运行时或合规禁用）。
	DisableElicitation bool
	// SessionNotifyMethod：可选，识别 CLI 专属的扩展会话通知方法（如自动压缩通知）。
	SessionNotifyMethod func(method string) bool
	// ExtractToolName：可选，从 tool_call / tool_call_update 的扩展元数据提取真实工具名。
	ExtractToolName func(u *util.Obj) string
}

type acpTurn struct {
	id     string
	mapper AcpMapper
	text   string
	denied bool
}

type pendingPerm struct {
	options []any
	raw     any
	p       *util.Future[Json]
}

func parseOptions(raw any) []any {
	arr, ok := raw.([]any)
	if !ok {
		return []any{}
	}
	out := []any{}
	for _, o := range arr {
		id, ok := getp(o, "optionId").(string)
		if !ok {
			continue
		}
		k, _ := getp(o, "kind").(string)
		e := O("id", id, "kind", k)
		if n, ok := getp(o, "name").(string); ok {
			e.Set("name", n)
		}
		out = append(out, e)
	}
	return out
}

func parseAvailableModeIDs(modes any) []string {
	arr, ok := getp(modes, "availableModes").([]any)
	if !ok || len(arr) == 0 {
		return nil
	}
	seen := map[string]bool{}
	var out []string
	for _, x := range arr {
		id, ok := getp(x, "id").(string)
		if !ok || id == "" || seen[id] {
			continue
		}
		seen[id] = true
		out = append(out, id)
	}
	return out
}

func parseCommands(raw any) []any {
	arr, ok := raw.([]any)
	if !ok {
		return []any{}
	}
	out := []any{}
	for _, c := range arr {
		name, ok := getp(c, "name").(string)
		if !ok {
			continue
		}
		e := O("name", name)
		if d, ok := getp(c, "description").(string); ok {
			e.Set("description", d)
		}
		if h, ok := getp(getp(c, "input"), "hint").(string); ok {
			e.Set("hint", h)
		}
		out = append(out, e)
	}
	return out
}

// AcpDriver：ACP 会话驱动（并发安全，无全局锁）。
type AcpDriver struct {
	Conn              *rpc.Connection
	o                 AcpDriverOptions
	hub               *clisdk.EventHub
	mu                sync.Mutex
	turn              *acpTurn
	perms             map[string]*pendingPerm
	permOrder         []string
	questions         map[string]*util.Future[Json]
	questionOrder     []string
	sid               *string
	exited            bool
	ModeID            *string
	AvailableModes    []string
	AvailableCommands []any
	AgentCapabilities Json
	SessionRaw        Json
	SessionTitle      string
}

func NewAcpDriver(o AcpDriverOptions) *AcpDriver {
	d := &AcpDriver{
		o: o, hub: clisdk.NewEventHub(), perms: map[string]*pendingPerm{},
		questions: map[string]*util.Future[Json]{}, AgentCapabilities: O(),
	}
	d.Conn = rpc.NewConnection(o.Child, rpc.Handlers{
		OnNotification: d.onNotification,
		OnRequest:      d.onRequest,
	}, o.RPC)
	o.Child.OnClose(func(code *int, _ string) {
		d.mu.Lock()
		d.exited = true
		d.mu.Unlock()
		d.cancelPermissions()
		var c any
		if code != nil {
			c = float64(*code)
		}
		d.hub.Emit(O("kind", "health", "state", "exited", "code", c))
		d.hub.End()
	})
	return d
}

func (d *AcpDriver) Events() *clisdk.Iter            { return d.hub.Iterate() }
func (d *AcpDriver) On(fn func(SessionEvent)) func() { return d.hub.On(fn) }
func (d *AcpDriver) SessionID() *string {
	d.mu.Lock()
	sid := d.sid
	d.mu.Unlock()
	return sid
}
func (d *AcpDriver) Closed() bool {
	d.mu.Lock()
	exited := d.exited
	d.mu.Unlock()
	return exited || d.Conn.IsClosed()
}
func (d *AcpDriver) TurnDenied() bool {
	d.mu.Lock()
	denied := d.turn != nil && d.turn.denied
	d.mu.Unlock()
	return denied
}
func (d *AcpDriver) InTurn() bool {
	d.mu.Lock()
	in := d.turn != nil
	d.mu.Unlock()
	return in
}

func (d *AcpDriver) newMapper() AcpMapper {
	if d.o.Mapper != nil {
		return d.o.Mapper()
	}
	return NewAcpMapperWithOptions(d.o.ExtractToolName)
}

func (d *AcpDriver) onNotification(method string, params Json) {
	// 扩展通知（如自动压缩）：仅由对应插件声明 SessionNotifyMethod 时放行，只取 auto_compact_*，其它内容与标准 session/update 重复
	ext := d.o.SessionNotifyMethod != nil && d.o.SessionNotifyMethod(method)
	if method != "session/update" && !ext {
		return
	}
	u, _ := params.Get("update").(*util.Obj)
	if u == nil {
		// (params.update ?? {})：非对象原始值读属性均为 undefined
		u = O()
	}
	if ext && !strings.HasPrefix(strQ(u.Get("sessionUpdate")), "auto_compact_") {
		return
	}
	if !ext {
		switch u.Get("sessionUpdate") {
		case "current_mode_update":
			mid := strQ(u.Get("currentModeId"))
			if mid == "" {
				mid = strQ(u.Get("modeId"))
			}
			if mid != "" {
				m := mid
				d.mu.Lock()
				d.ModeID = &m
				d.mu.Unlock()
			}
		case "config_option_update", "config_options_update":
			if opts := u.Get("configOptions"); opts != nil {
				d.mu.Lock()
				if d.SessionRaw == nil {
					d.SessionRaw = O()
				}
				d.SessionRaw.Set("configOptions", opts)
				d.mu.Unlock()
			}
		case "session_info_update":
			if title, ok := u.Get("title").(string); ok {
				if trimmed := strings.TrimSpace(title); trimmed != "" {
					d.mu.Lock()
					d.SessionTitle = trimmed
					d.mu.Unlock()
				}
			}
		}
	}
	if u.Get("sessionUpdate") == "available_commands_update" {
		cmds := parseCommands(u.Get("availableCommands"))
		d.mu.Lock()
		d.AvailableCommands = cmds
		d.mu.Unlock()
		d.hub.Emit(O("kind", "commands", "commands", cmds))
		return
	}

	var emitEvs []SessionEvent
	d.mu.Lock()
	turn := d.turn
	if turn != nil {
		evs := turn.mapper.Update(u)
		for _, ev := range evs {
			turn.text = clisdk.AppendText(turn.text, ev)
			emitEvs = append(emitEvs, O("kind", "harness", "event", ev, "turnId", turn.id))
		}
		d.mu.Unlock()
	} else {
		d.mu.Unlock()
		evs := d.newMapper().Update(u)
		for _, ev := range evs {
			emitEvs = append(emitEvs, O("kind", "harness", "event", ev))
		}
	}
	for _, e := range emitEvs {
		d.hub.Emit(e)
	}
}

func (d *AcpDriver) onRequest(method string, params Json) *util.Future[any] {
	if method == "elicitation/create" {
		mode, _ := params.Get("mode").(string)
		if mode != "form" {
			// 只广告了 form。URL 和别的模式按协议拒绝，不挂住这一轮，也不当作用户点了取消。
			return util.RejectedFuture[any](errors.New("unsupported elicitation mode"))
		}
		return d.beginQuestion(method, params)
	}
	if method != "session/request_permission" {
		return util.RejectedFuture[any](errors.New("unsupported client method " + method))
	}
	id := strOr(d.o.PermissionIDPrefix, "acp-perm-") + pick(d.o.NewID)()
	options := parseOptions(params.Get("options"))
	call := params.Get("toolCall")
	ap := util.NewFuture[Json]()

	d.mu.Lock()
	d.perms[id] = &pendingPerm{options: options, raw: params.Get("options"), p: ap}
	d.permOrder = append(d.permOrder, id)
	var turnID string
	if d.turn != nil {
		turnID = d.turn.id
	}
	d.mu.Unlock()

	req := O("summary", PermissionSummary(params))
	if t, ok := getp(call, "toolCallId").(string); ok {
		req.Set("toolUseId", t)
	}
	if tn := firstNonEmptyStr(getp(call, "title"), getp(call, "name"), getp(call, "kind")); tn != "" {
		req.Set("toolName", tn)
	}
	if ri := getp(call, "rawInput"); ri != nil {
		// 预览会显示在审批卡上并随受管会话的检查点落盘：先把凭据 / 密钥打码
		if preview := clip(util.Stringify(secretredact.Value(ri)), 2000); preview != "" && preview != "{}" {
			req.Set("argsPreview", preview)
		}
	}
	req.Set("options", options).Set("method", method)
	e := O("kind", "permission", "id", id, "request", req)
	if turnID != "" {
		e.Set("turnId", turnID)
	}
	d.hub.Emit(e)
	return util.AsyncFuture(func() (any, error) {
		answer, _ := ap.Wait()
		d.mu.Lock()
		d.deletePermLocked(id)
		var optionID string
		var has bool
		if answer.Has("optionId") {
			optionID, has = answer.Get("optionId").(string)
			has = has && optionID != ""
			// 精确选项也要记拒绝：受管运行时据 turn.denied 判定这一轮没有成功
			if has && d.turn != nil {
				if allows, known := acpOptionAllows(optionKind(options, optionID)); known && !allows {
					d.turn.denied = true
				}
			}
		} else if answer.Get("decision") == "cancel" {
			has = false
		} else {
			allow := answer.Get("decision") == "allow"
			if !allow && d.turn != nil {
				d.turn.denied = true
			}
			optionID, has = PickPermissionOption(params.Get("options"), allow)
			has = has && optionID != ""
		}
		d.mu.Unlock()
		if has {
			return O("outcome", O("outcome", "selected", "optionId", optionID)), nil
		}
		return O("outcome", O("outcome", "cancelled")), nil
	})
}

func (d *AcpDriver) deletePermLocked(id string) {
	delete(d.perms, id)
	for i, x := range d.permOrder {
		if x == id {
			d.permOrder = append(d.permOrder[:i:i], d.permOrder[i+1:]...)
			return
		}
	}
}

func (d *AcpDriver) RespondPermission(id string, answer Json) bool {
	d.mu.Lock()
	p := d.perms[id]
	d.mu.Unlock()
	if p == nil {
		return false
	}
	if answer != nil && answer.Has("optionId") {
		optionID, _ := answer.Get("optionId").(string)
		var allow *bool
		if v, ok := answer.Get("allow").(bool); ok {
			allow = &v
		}
		if _, err := d.CheckPermissionOption(id, optionID, allow); err != nil {
			return false
		}
	}
	p.p.Resolve(answer)
	return true
}

// ErrPermissionOption：答复里的 optionId 不属于这次请求下发的选项，或与 allow 语义相反。
var ErrPermissionOption = errors.New("ACP permission option is not offered for this request or contradicts allow")

// CheckPermissionOption 校验 optionId 属于这次权限请求下发的 options；allow 非 nil 时，
// 选项的已知语义（allow_* / reject_*）必须与之一致。返回该选项是否表示拒绝。
func (d *AcpDriver) CheckPermissionOption(id, optionID string, allow *bool) (rejects bool, err error) {
	d.mu.Lock()
	p := d.perms[id]
	d.mu.Unlock()
	if p == nil || optionID == "" {
		return false, ErrPermissionOption
	}
	found := false
	kind := ""
	for _, o := range p.options {
		if oid, _ := getp(o, "id").(string); oid == optionID {
			found = true
			kind, _ = getp(o, "kind").(string)
			break
		}
	}
	if !found {
		return false, ErrPermissionOption
	}
	allows, known := acpOptionAllows(kind)
	if allow != nil && known && allows != *allow {
		return false, ErrPermissionOption
	}
	return known && !allows, nil
}

// acpOptionAllows：按 ACP kind（allow_once / allow_always / reject_once / reject_always）判断选项语义，
// 与渲染进程卡片的判定一致（kind 含 reject / deny 为拒绝，含 allow 为允许）。kind 缺失或自定义时 known=false：
// 不做 allow 一致性校验，也不据此标记拒绝。
func acpOptionAllows(kind string) (allows, known bool) {
	k := strings.ToLower(strings.TrimSpace(kind))
	switch {
	case strings.Contains(k, "reject"), strings.Contains(k, "deny"):
		return false, true
	case strings.Contains(k, "allow"):
		return true, true
	}
	return false, false
}

func optionKind(options []any, optionID string) string {
	for _, o := range options {
		if oid, _ := getp(o, "id").(string); oid == optionID {
			k, _ := getp(o, "kind").(string)
			return k
		}
	}
	return ""
}

func (d *AcpDriver) HasPermission(id string) bool {
	d.mu.Lock()
	ok := d.perms[id] != nil
	d.mu.Unlock()
	return ok
}

func (d *AcpDriver) beginQuestion(method string, params Json) *util.Future[any] {
	id := strOr(d.o.PermissionIDPrefix, "acp-perm-") + pick(d.o.NewID)()
	ap := util.NewFuture[Json]()

	d.mu.Lock()
	d.questions[id] = ap
	d.questionOrder = append(d.questionOrder, id)
	var turnID string
	if d.turn != nil {
		turnID = d.turn.id
	}
	d.mu.Unlock()

	e := O("kind", "question", "id", id, "method", method, "params", params)
	if turnID != "" {
		e.Set("turnId", turnID)
	}
	d.hub.Emit(e)
	return util.AsyncFuture(func() (any, error) {
		answer, err := ap.Wait()
		d.mu.Lock()
		d.deleteQuestionLocked(id)
		d.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if answer == nil {
			answer = O()
		}
		return answer, nil
	})
}

func (d *AcpDriver) deleteQuestionLocked(id string) {
	delete(d.questions, id)
	for i, x := range d.questionOrder {
		if x == id {
			d.questionOrder = append(d.questionOrder[:i:i], d.questionOrder[i+1:]...)
			return
		}
	}
}

// RespondQuestion：把问题卡的协议结果写回 elicitation/create。
func (d *AcpDriver) RespondQuestion(id string, body Json, cancel bool) bool {
	d.mu.Lock()
	p := d.questions[id]
	if p == nil {
		d.mu.Unlock()
		return false
	}
	d.deleteQuestionLocked(id)
	d.mu.Unlock()
	if cancel {
		p.Reject(errQuestionCancelled)
		return true
	}
	if body == nil {
		body = O()
	}
	p.Resolve(body)
	return true
}

func (d *AcpDriver) cancelPermissions() {
	d.mu.Lock()
	var permFutures []*util.Future[Json]
	for _, id := range append([]string{}, d.permOrder...) {
		if p := d.perms[id]; p != nil {
			permFutures = append(permFutures, p.p)
		}
	}
	var qFutures []*util.Future[Json]
	for _, id := range append([]string{}, d.questionOrder...) {
		if q := d.questions[id]; q != nil {
			d.deleteQuestionLocked(id)
			qFutures = append(qFutures, q)
		}
	}
	d.mu.Unlock()

	for _, pf := range permFutures {
		pf.Resolve(O("decision", "cancel"))
	}
	for _, qf := range qFutures {
		qf.Reject(errQuestionCancelled)
	}
}

func sigOpts(s *util.AbortSignal) rpc.RequestOptions {
	return rpc.RequestOptions{Signal: s}
}

// acpClientCaps：会话握手广告 form elicitation（问题卡）。没广告的模式（URL）代理不该发。
// 调用方已经给了非空的 elicitation 对象时保留，不覆盖；disableElicitation 为 true 时跳过注入。
func acpClientCaps(caps Json, disableElicitation bool) Json {
	if caps == nil {
		caps = O("fs", O("readTextFile", false, "writeTextFile", false))
	}
	if disableElicitation {
		return caps
	}
	if elic, ok := caps.Get("elicitation").(*util.Obj); ok && elic != nil {
		return caps
	}
	next := caps.Clone()
	next.Set("elicitation", O("form", O()))
	return next
}

func (d *AcpDriver) withSessionDirs(params *util.Obj, extraDirs []string) *util.Obj {
	if len(extraDirs) == 0 {
		return params
	}
	d.mu.Lock()
	ac := d.AgentCapabilities
	d.mu.Unlock()
	sc, _ := ac.Get("sessionCapabilities").(*util.Obj)
	if sc == nil || !util.Truthy(sc.Get("additionalDirectories")) {
		return params
	}
	dirs := make([]any, len(extraDirs))
	for i, x := range extraDirs {
		dirs[i] = x
	}
	return params.Set("additionalDirectories", dirs)
}

func (d *AcpDriver) finishSession(sid string, modes any, resumed, hadResume bool, pv any) StartResult {
	d.mu.Lock()
	s := sid
	d.sid = &s
	d.AvailableModes = parseAvailableModeIDs(modes)
	modeNow := getp(modes, "currentModeId")
	if m, ok := modeNow.(string); ok {
		d.ModeID = &m
	}
	if d.SessionRaw != nil {
		if title, ok := d.SessionRaw.Get("title").(string); ok {
			if trimmed := strings.TrimSpace(title); trimmed != "" {
				d.SessionTitle = trimmed
			}
		}
	}
	prompt := d.AgentCapabilities.Get("promptCapabilities")
	loadCap := d.supportsLoadSessionLocked()
	resumeCap := d.hasSessionCapabilityLocked("resume")
	listCap := d.hasSessionCapabilityLocked("list")
	d.mu.Unlock()

	d.hub.Emit(O("kind", "health", "state", "ready"))
	res := O("sessionId", sid)
	if hadResume {
		res.Set("resumed", resumed)
	}
	if m, ok := modeNow.(string); ok {
		res.Set("currentModeId", m)
	}
	if ver, ok := pv.(float64); ok {
		res.Set("version", util.FormatNumber(ver))
	}
	res.Set("capabilities", O(
		"loadSession", loadCap,
		"resumeSession", resumeCap,
		"listSessions", listCap,
		"images", getp(prompt, "image") == true,
		"audio", getp(prompt, "audio") == true,
	))
	return res
}

func parseReturnedSessionID(r any) string {
	v := getp(r, "sessionId")
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	if util.Truthy(v) {
		return util.JSString(v)
	}
	return ""
}

var (
	silentAcpAuthMethodRe = regexp.MustCompile("(?i)^(?:cached[_-]?token|oauth|api[_-]?key|env[_-]?key|deployment(?:[_-]?key)?|token)$")
	cachedTokenAcpAuthRe  = regexp.MustCompile("(?i)^cached[_-]?token$")
)

func extractAcpAuthMeta(initResult any) (defaultID string, methodIDs []string) {
	if meta := getp(initResult, "_meta"); meta != nil {
		if s, ok := getp(meta, "defaultAuthMethodId").(string); ok {
			defaultID = strings.TrimSpace(s)
		}
	}
	if defaultID == "" {
		if s, ok := getp(initResult, "defaultAuthMethodId").(string); ok {
			defaultID = strings.TrimSpace(s)
		}
	}
	if arr, ok := getp(initResult, "authMethods").([]any); ok {
		for _, item := range arr {
			if id, ok := getp(item, "id").(string); ok {
				if trimmed := strings.TrimSpace(id); trimmed != "" {
					methodIDs = append(methodIDs, trimmed)
				}
			}
		}
	}
	return defaultID, methodIDs
}

// SelectSilentAcpAuthMethod selects an authentication methodId that can complete
// silently without interactive browser prompts (e.g., cached_token / api_key / oauth).
func SelectSilentAcpAuthMethod(initResult any) string {
	defaultID, methodIDs := extractAcpAuthMeta(initResult)
	if defaultID != "" {
		if silentAcpAuthMethodRe.MatchString(defaultID) {
			return defaultID
		}
		return ""
	}
	if len(methodIDs) == 0 {
		return ""
	}
	for _, id := range methodIDs {
		if cachedTokenAcpAuthRe.MatchString(id) {
			return id
		}
	}
	for _, id := range methodIDs {
		if !silentAcpAuthMethodRe.MatchString(id) {
			return ""
		}
	}
	return methodIDs[0]
}

// IsInteractiveOnlyAcpAuth reports whether the initialize payload advertises
// authentication methods that require interactive sign-in (no silent method available).
func IsInteractiveOnlyAcpAuth(initResult any) bool {
	defaultID, methodIDs := extractAcpAuthMeta(initResult)
	if defaultID != "" {
		return !silentAcpAuthMethodRe.MatchString(defaultID)
	}
	if len(methodIDs) > 0 {
		return SelectSilentAcpAuthMethod(initResult) == ""
	}
	return false
}

func isAcpMethodNotFound(err error) bool {
	if err == nil {
		return false
	}
	low := strings.ToLower(err.Error())
	return strings.Contains(low, "method not found") || strings.Contains(low, "-32601")
}

// AuthenticateSilent sends an ACP `authenticate` handshake before `session/new`
// when initialize advertises a silent auth method, ignoring unsupported -32601 agents.
func AuthenticateSilent(conn *rpc.Connection, initResult any, opts rpc.RequestOptions) error {
	if conn == nil {
		return nil
	}
	methodID := SelectSilentAcpAuthMethod(initResult)
	if methodID == "" {
		return nil
	}
	_, err := conn.Request("authenticate", O("methodId", methodID), opts).Wait()
	if err != nil && isAcpMethodNotFound(err) {
		return nil
	}
	return err
}

// Initialize：仅发送 initialize 握手并保存对端 agentCapabilities。
func (d *AcpDriver) Initialize(signal *util.AbortSignal) *util.Future[Json] {
	return util.AsyncFuture(func() (Json, error) {
		params := O("protocolVersion", float64(1), "clientCapabilities", acpClientCaps(d.o.ClientCapabilities, d.o.DisableElicitation))
		if d.o.ClientInfo != nil {
			params.Set("clientInfo", d.o.ClientInfo)
		}
		initV, err := d.Conn.Request("initialize", params, sigOpts(signal)).Wait()
		if err != nil {
			return nil, err
		}
		if err := AuthenticateSilent(d.Conn, initV, sigOpts(signal)); err != nil {
			return nil, err
		}
		d.mu.Lock()
		if ac, ok := getp(initV, "agentCapabilities").(*util.Obj); ok {
			d.AgentCapabilities = ac
		} else {
			d.AgentCapabilities = O()
		}
		d.mu.Unlock()
		res := O()
		if obj, ok := initV.(*util.Obj); ok {
			res = obj
		}
		return res, nil
	})
}

// LoadSession：仅发送 session/load（不静默退回 session/new）。
func (d *AcpDriver) LoadSession(sessionID, cwd string, mcp any, extraDirs []string, signal *util.AbortSignal) *util.Future[StartResult] {
	return util.AsyncFuture(func() (StartResult, error) {
		if sessionID == "" {
			return nil, errors.New("ACP session/load requires sessionId")
		}
		if mcp == nil {
			mcp = []any{}
		}
		r, err := d.Conn.Request("session/load", d.withSessionDirs(O("sessionId", sessionID, "cwd", cwd, "mcpServers", mcp), extraDirs), sigOpts(signal)).Wait()
		if err != nil {
			return nil, err
		}
		if ret := parseReturnedSessionID(r); ret != "" && ret != sessionID {
			return nil, errors.New("ACP session/load returned mismatched sessionId")
		}
		d.mu.Lock()
		d.SessionRaw = util.AsObj(r)
		d.mu.Unlock()
		return d.finishSession(sessionID, getp(r, "modes"), true, true, nil), nil
	})
}

// ResumeSession：发送 session/resume（不静默退回 session/new）。
func (d *AcpDriver) ResumeSession(sessionID, cwd string, mcp any, extraDirs []string, signal *util.AbortSignal) *util.Future[StartResult] {
	return util.AsyncFuture(func() (StartResult, error) {
		if sessionID == "" {
			return nil, errors.New("ACP session/resume requires sessionId")
		}
		if mcp == nil {
			mcp = []any{}
		}
		r, err := d.Conn.Request("session/resume", d.withSessionDirs(O("sessionId", sessionID, "cwd", cwd, "mcpServers", mcp), extraDirs), sigOpts(signal)).Wait()
		if err != nil {
			return nil, err
		}
		if ret := parseReturnedSessionID(r); ret != "" && ret != sessionID {
			return nil, errors.New("ACP session/resume returned mismatched sessionId")
		}
		d.mu.Lock()
		d.SessionRaw = util.AsObj(r)
		d.mu.Unlock()
		return d.finishSession(sessionID, getp(r, "modes"), true, true, nil), nil
	})
}

// ListSessions：发送 session/list 列举对端历史会话。
func (d *AcpDriver) ListSessions(cwd, cursor string, signal *util.AbortSignal) *util.Future[Json] {
	return util.AsyncFuture(func() (Json, error) {
		params := O()
		if strings.TrimSpace(cwd) != "" {
			params.Set("cwd", cwd)
		}
		if strings.TrimSpace(cursor) != "" {
			params.Set("cursor", cursor)
		}
		r, err := d.Conn.Request("session/list", params, sigOpts(signal)).Wait()
		if err != nil {
			return nil, err
		}
		sessions := []any{}
		if arr, ok := getp(r, "sessions").([]any); ok {
			for _, item := range arr {
				o := util.AsObj(item)
				if o == nil {
					continue
				}
				sid := firstNonEmptyStr(o.Get("sessionId"), o.Get("id"))
				if sid == "" {
					continue
				}
				row := O("sessionId", sid)
				if c := firstNonEmptyStr(o.Get("cwd")); c != "" {
					row.Set("cwd", c)
				}
				if title := firstNonEmptyStr(o.Get("title")); title != "" {
					row.Set("title", title)
				}
				if updated := o.Get("updatedAt"); updated != nil {
					row.Set("updatedAt", updated)
				} else if updated := o.Get("updated_at"); updated != nil {
					row.Set("updatedAt", updated)
				}
				sessions = append(sessions, row)
			}
		}
		out := O("sessions", sessions)
		if nc := firstNonEmptyStr(getp(r, "nextCursor"), getp(r, "next_cursor")); nc != "" {
			out.Set("nextCursor", nc)
		}
		return out, nil
	})
}

// NewSession：仅发送 session/new。
func (d *AcpDriver) NewSession(cwd string, mcp any, extraDirs []string, signal *util.AbortSignal) *util.Future[StartResult] {
	return util.AsyncFuture(func() (StartResult, error) {
		if mcp == nil {
			mcp = []any{}
		}
		r, err := d.Conn.Request("session/new", d.withSessionDirs(O("cwd", cwd, "mcpServers", mcp), extraDirs), sigOpts(signal)).Wait()
		if err != nil {
			return nil, err
		}
		sid := parseReturnedSessionID(r)
		if sid == "" {
			return nil, errors.New("ACP agent returned no session")
		}
		d.mu.Lock()
		d.SessionRaw = util.AsObj(r)
		d.mu.Unlock()
		return d.finishSession(sid, getp(r, "modes"), false, true, nil), nil
	})
}

func (d *AcpDriver) Start(o clisdk.StartOptions) *util.Future[StartResult] {
	return util.AsyncFuture(func() (StartResult, error) {
		opts := sigOpts(o.Signal)
		initV, err := d.Initialize(o.Signal).Wait()
		if err != nil {
			return nil, err
		}
		var mcp any = []any{}
		if o.McpServers != nil {
			mcp = o.McpServers
		}
		var sid string
		var modes any
		resumed := false
		hadResume := o.ResumeID != nil && *o.ResumeID != ""
		// 续接失败不静默：原因随结果的 resumeError 返回，由调用方记日志 / 提示，再退回 session/new
		var resumeErrs []string
		if hadResume && d.supportsLoadSession() {
			resumeID := *o.ResumeID
			r, err := d.Conn.Request("session/load", d.withSessionDirs(O("sessionId", resumeID, "cwd", o.Cwd, "mcpServers", mcp), o.AdditionalDirectories), opts).Wait()
			if err == nil {
				if ret := parseReturnedSessionID(r); ret != "" && ret != resumeID {
					resumeErrs = append(resumeErrs, "session/load returned mismatched sessionId")
				} else {
					modes = getp(r, "modes")
					d.mu.Lock()
					d.SessionRaw = util.AsObj(r)
					d.mu.Unlock()
					resumed = true
					sid = resumeID
				}
			} else {
				resumeErrs = append(resumeErrs, "session/load: "+err.Error())
			}
		}
		if sid == "" && hadResume && d.SupportsResumeSession() {
			resumeID := *o.ResumeID
			r, err := d.Conn.Request("session/resume", d.withSessionDirs(O("sessionId", resumeID, "cwd", o.Cwd, "mcpServers", mcp), o.AdditionalDirectories), opts).Wait()
			// 与 ResumeSession 一致：返回的 sessionId 不同视为续接失败
			if err == nil {
				if ret := parseReturnedSessionID(r); ret != "" && ret != resumeID {
					resumeErrs = append(resumeErrs, "session/resume returned mismatched sessionId")
				} else {
					modes = getp(r, "modes")
					d.mu.Lock()
					d.SessionRaw = util.AsObj(r)
					d.mu.Unlock()
					resumed = true
					sid = resumeID
				}
			} else {
				resumeErrs = append(resumeErrs, "session/resume: "+err.Error())
			}
		}
		if sid == "" {
			r, err := d.Conn.Request("session/new", d.withSessionDirs(O("cwd", o.Cwd, "mcpServers", mcp), o.AdditionalDirectories), opts).Wait()
			if err != nil {
				return nil, err
			}
			sid = parseReturnedSessionID(r)
			modes = getp(r, "modes")
			d.mu.Lock()
			d.SessionRaw = util.AsObj(r)
			d.mu.Unlock()
		}
		if sid == "" {
			return nil, errors.New("ACP agent returned no session")
		}
		var pv any
		if initV != nil {
			pv = initV.Get("protocolVersion")
		}
		res := d.finishSession(sid, modes, resumed, hadResume, pv)
		if hadResume && !resumed {
			reason := strings.Join(resumeErrs, "; ")
			if reason == "" {
				reason = "agent supports neither session/load nor session/resume"
			}
			res.Set("resumeError", reason)
		}
		return res, nil
	})
}

func (d *AcpDriver) requireSession() (string, error) {
	d.mu.Lock()
	sid := d.sid
	d.mu.Unlock()
	if sid == nil || *sid == "" {
		return "", errors.New("ACP session not started")
	}
	return *sid, nil
}

func (d *AcpDriver) SetPermissionMode(modeID string) *util.Future[string] {
	return d.SetPermissionModeSignal(modeID, nil)
}

func (d *AcpDriver) SetPermissionModeSignal(modeID string, signal *util.AbortSignal) *util.Future[string] {
	return util.AsyncFuture(func() (string, error) {
		sid, err := d.requireSession()
		if err != nil {
			return "", err
		}
		if _, err := d.Conn.Request("session/set_mode", O("sessionId", sid, "modeId", modeID), sigOpts(signal)).Wait(); err != nil {
			return "", err
		}
		d.mu.Lock()
		m := modeID
		d.ModeID = &m
		d.mu.Unlock()
		return "applied", nil
	})
}

func (d *AcpDriver) SetSessionModel(modelID string) *util.Future[struct{}] {
	return util.AsyncFuture(func() (struct{}, error) {
		sid, err := d.requireSession()
		if err != nil {
			return struct{}{}, err
		}
		_, err = d.Conn.Request("session/set_model", O("sessionId", sid, "modelId", modelID), rpc.RequestOptions{}).Wait()
		return struct{}{}, err
	})
}

func (d *AcpDriver) SetConfigOption(configID string, value any) *util.Future[struct{}] {
	return util.AsyncFuture(func() (struct{}, error) {
		sid, err := d.requireSession()
		if err != nil {
			return struct{}{}, err
		}
		_, err = d.Conn.Request("session/set_config_option", O("sessionId", sid, "configId", configID, "value", value), rpc.RequestOptions{}).Wait()
		return struct{}{}, err
	})
}

func (d *AcpDriver) SetModel(model, effort *string) *util.Future[string] {
	return util.AsyncFuture(func() (string, error) {
		if model == nil && effort == nil {
			return "restart", nil
		}
		if model != nil && *model != "" {
			if _, err := d.SetSessionModel(*model).Wait(); err != nil {
				return "", err
			}
		}
		if effort != nil && *effort != "" {
			if _, err := d.SetConfigOption("reasoning_effort", *effort).Wait(); err != nil {
				return "", err
			}
		}
		return "applied", nil
	})
}

func (d *AcpDriver) Send(input TurnInput) *util.Future[TurnResult] {
	return d.runTurn("session/prompt", func(sessionID string) Json {
		var prompt any
		if input.Blocks != nil {
			prompt = input.Blocks
		} else {
			prompt = []any{O("type", "text", "text", input.Text)}
		}
		return O("sessionId", sessionID, "prompt", prompt)
	}, input, false)
}

// Compact：手动压缩上下文（扩展方法，如 Grok 的 `_x.ai/compact_conversation`，参数 {sessionId}）。
// 按一轮处理：期间的更新带这一轮的 id；自己补上「压缩中 / 清状态」，CLI 另发不发 auto_compact_* 都一样。
// 方法不存在等 RPC 错误照常 reject（*rpc.Error），由调用方决定退回什么。
func (d *AcpDriver) Compact(method string, input TurnInput) *util.Future[TurnResult] {
	return d.runTurn(method, func(sessionID string) Json { return O("sessionId", sessionID) }, input, true)
}

func (d *AcpDriver) runTurn(method string, params func(sessionID string) Json, input TurnInput, compacting bool) *util.Future[TurnResult] {
	mapper := d.newMapper()
	d.mu.Lock()
	if d.sid == nil || *d.sid == "" {
		d.mu.Unlock()
		return util.RejectedFuture[TurnResult](errors.New("ACP session not started"))
	}
	if d.turn != nil {
		d.mu.Unlock()
		return util.RejectedFuture[TurnResult](errors.New("previous turn still running"))
	}
	sessionID := *d.sid
	turn := &acpTurn{id: pick(d.o.NewID)(), mapper: mapper}
	d.turn = turn
	d.mu.Unlock()

	emit := func(ev Ev) {
		d.mu.Lock()
		turn.text = clisdk.AppendText(turn.text, ev)
		d.mu.Unlock()
		d.hub.Emit(O("kind", "harness", "event", ev, "turnId", turn.id))
	}
	if compacting {
		emit(O("type", "status", "kind", "compact"))
	}

	ms := AcpPromptIdleMs
	if d.o.PromptIdleMs != nil {
		ms = *d.o.PromptIdleMs
	}
	req := d.Conn.Request(method, params(sessionID), rpc.RequestOptions{
		Idle: true, TimeoutMs: &ms, Signal: input.Signal,
		OnTimeout: func() {
			d.Interrupt()
			if input.OnTimeout != nil {
				input.OnTimeout()
			}
		},
	})

	return util.AsyncFuture(func() (TurnResult, error) {
		defer func() {
			if compacting {
				emit(O("type", "status", "kind", "clear"))
			}
			d.mu.Lock()
			if d.turn == turn {
				d.turn = nil
			}
			d.mu.Unlock()
		}()
		r, err := req.Wait()
		if err != nil {
			return nil, err
		}

		d.mu.Lock()
		flushed := turn.mapper.Flush()
		for _, ev := range flushed {
			turn.text = clisdk.AppendText(turn.text, ev)
		}
		ctx := turn.mapper.Context()
		finalText := turn.text
		denied := turn.denied
		d.mu.Unlock()

		for _, ev := range flushed {
			d.hub.Emit(O("kind", "harness", "event", ev, "turnId", turn.id))
		}
		merged := extractAcpPromptUsage(r)
		if ctx != nil && ctx.Len() > 0 {
			if merged == nil {
				merged = O()
			}
			merged.Assign(ctx)
		}
		var stop any = "end_turn"
		if v := getp(r, "stopReason"); v != nil {
			stop = v
		}
		res := O("turnId", turn.id, "stopReason", stop, "text", finalText, "sessionId", sessionID)
		if merged != nil && merged.Len() > 0 {
			res.Set("usage", merged)
		}
		if denied {
			res.Set("denied", true)
		}
		if _, u := r.(util.JSUndefined); !u {
			res.Set("raw", r)
		}
		return res, nil
	})
}

func pickNonNeg(u *util.Obj, keys ...string) (float64, bool) {
	for _, k := range keys {
		if f, ok := nonNegNum(u.Get(k)); ok {
			return f, true
		}
	}
	return 0, false
}

func extractAcpPromptUsage(r any) *util.Obj {
	u := util.AsObj(getp(r, "usage"))
	if u == nil {
		return nil
	}
	out := O()
	if v, ok := pickNonNeg(u, "inputTokens", "input_tokens", "promptTokens", "prompt_tokens"); ok {
		out.Set("inputTokens", v)
	}
	if v, ok := pickNonNeg(u, "outputTokens", "output_tokens", "completionTokens", "completion_tokens"); ok {
		out.Set("outputTokens", v)
	}
	if v, ok := pickNonNeg(u, "cachedReadTokens", "cacheReadTokens", "cachedInputTokens", "cache_read_input_tokens", "cached_input_tokens", "cached_read_tokens"); ok {
		out.Set("cacheReadTokens", v)
	}
	if v, ok := pickNonNeg(u, "cachedWriteTokens", "cacheWriteTokens", "cache_creation_input_tokens", "cache_write_tokens", "cached_write_tokens"); ok {
		out.Set("cacheWriteTokens", v)
	}
	if v, ok := pickNonNeg(u, "thoughtTokens", "thought_tokens", "reasoningTokens", "reasoning_tokens"); ok {
		out.Set("thoughtTokens", v)
	}
	if v, ok := pickNonNeg(u, "totalTokens", "total_tokens"); ok {
		out.Set("totalTokens", v)
	}
	if v, ok := nonNegNum(u.Get("costUsd")); ok {
		out.Set("costUsd", v)
	} else if c := util.AsObj(u.Get("cost")); c != nil {
		if v, ok := nonNegNum(c.Get("amount")); ok {
			cur := strings.TrimSpace(strQ(c.Get("currency")))
			if cur == "" || strings.EqualFold(cur, "USD") {
				out.Set("costUsd", v)
			}
		}
	}
	if out.Len() == 0 {
		return nil
	}
	return out
}

// Steer：有扩展方法、有进行中的轮次和会话时发 {sessionId, text}；CLI 报错 = false。
func (d *AcpDriver) Steer(text string) *util.Future[bool] {
	method := d.o.SteerMethod
	d.mu.Lock()
	if method == "" || d.turn == nil || d.sid == nil || *d.sid == "" {
		d.mu.Unlock()
		return util.ResolvedFuture(false)
	}
	sid := *d.sid
	d.mu.Unlock()
	req := d.Conn.Request(method, O("sessionId", sid, "text", text), rpc.RequestOptions{})
	return util.AsyncFuture(func() (bool, error) {
		_, err := req.Wait()
		return err == nil, nil
	})
}

func (d *AcpDriver) Interrupt() *util.Future[struct{}] {
	d.mu.Lock()
	var sid string
	if d.sid != nil {
		sid = *d.sid
	}
	d.mu.Unlock()
	if sid != "" {
		d.Conn.Notify("session/cancel", O("sessionId", sid))
	}
	d.cancelPermissions()
	return util.ResolvedFuture(struct{}{})
}

// SupportsCloseSession：检查对端是否在 agentCapabilities 中声明了 sessionCapabilities.close。
func (d *AcpDriver) SupportsCloseSession() bool {
	d.mu.Lock()
	ok := d.hasSessionCapabilityLocked("close")
	d.mu.Unlock()
	return ok
}

// SupportsResumeSession：检查对端是否声明了 sessionCapabilities.resume。
func (d *AcpDriver) SupportsResumeSession() bool {
	d.mu.Lock()
	ok := d.hasSessionCapabilityLocked("resume")
	d.mu.Unlock()
	return ok
}

// SupportsListSessions：检查对端是否声明了 sessionCapabilities.list。
func (d *AcpDriver) SupportsListSessions() bool {
	d.mu.Lock()
	ok := d.hasSessionCapabilityLocked("list")
	d.mu.Unlock()
	return ok
}

func (d *AcpDriver) hasSessionCapabilityLocked(name string) bool {
	if d.AgentCapabilities == nil {
		return false
	}
	for _, capKey := range []string{"sessionCapabilities", "session_capabilities"} {
		if sc := util.AsObj(d.AgentCapabilities.Get(capKey)); sc != nil {
			if v := sc.Get(name); v != nil {
				if b, ok := v.(bool); ok {
					return b
				}
				return true
			}
		}
	}
	return false
}

// supportsLoadSession：未返回 AgentCapabilities（精简 ACP 实现/测试桩）时默认允许尝试；
// 声明了 AgentCapabilities 时仅在显式支持 loadSession / sessionCapabilities.load 时发送 session/load。
func (d *AcpDriver) supportsLoadSession() bool {
	d.mu.Lock()
	ok := d.supportsLoadSessionLocked()
	d.mu.Unlock()
	return ok
}

func (d *AcpDriver) supportsLoadSessionLocked() bool {
	if d.AgentCapabilities == nil || d.AgentCapabilities.Len() == 0 {
		return true
	}
	for _, k := range []string{"loadSession", "load_session"} {
		if v := d.AgentCapabilities.Get(k); v != nil {
			b, ok := v.(bool)
			return !ok || b
		}
	}
	for _, capKey := range []string{"sessionCapabilities", "session_capabilities"} {
		if sc := util.AsObj(d.AgentCapabilities.Get(capKey)); sc != nil {
			if v := sc.Get("load"); v != nil {
				if b, ok := v.(bool); ok {
					return b
				}
				return true
			}
		}
	}
	return false
}

// CloseSession：按 ACP sessionCapabilities.close 发送 session/close（best-effort）并清除 d.sid。
func (d *AcpDriver) CloseSession(timeoutMs int) *util.Future[struct{}] {
	d.mu.Lock()
	if d.exited || d.sid == nil || *d.sid == "" || !d.hasSessionCapabilityLocked("close") {
		d.mu.Unlock()
		return util.ResolvedFuture(struct{}{})
	}
	sid := *d.sid
	d.sid = nil
	d.mu.Unlock()
	if d.Conn.IsClosed() {
		return util.ResolvedFuture(struct{}{})
	}
	opts := rpc.RequestOptions{}
	if timeoutMs > 0 {
		opts.TimeoutMs = &timeoutMs
	}
	req := d.Conn.Request("session/close", O("sessionId", sid), opts)
	return util.AsyncFuture(func() (struct{}, error) {
		_, _ = req.Wait()
		return struct{}{}, nil
	})
}

func (d *AcpDriver) Close() *util.Future[struct{}] {
	d.cancelPermissions()
	clisdk.EndChild(d.o.Child, d.o.Kill)
	return util.ResolvedFuture(struct{}{})
}
