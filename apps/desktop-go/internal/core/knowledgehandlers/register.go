// Package knowledgehandlers 把知识库 / 记忆 / 定时 / 本地模型 / 导出 / 扩展 / 任务 / 连接的 114 个契约过程
// 经 contract.CallTyped 挂到 Router（契约 knowledge / tasks / connections 域）。
package knowledgehandlers

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/contract/gen"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/connections"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/foundation/deps"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/extensions"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/knowledge"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/local"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/memory"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/schedule"
	"github.com/Cookieboty/nomi-ai/apps/desktop-go/internal/core/intelligence/tasks"
)

// Declared：APP_DOMAINS.knowledge.errors
var Declared = map[string]bool{
	"KB_DENIED": true, "KB_EMPTY": true, "KB_LOCAL_ONLY": true, "KB_USER_DENIED": true, "KB_OCR_MISSING": true,
	"MEM_BAD_SUMMARY": true, "MEM_SUMMARIZE_FAILED": true, "MEM_NOT_FOUND": true, "MEM_EMPTY": true,
	"SCHED_INVALID": true, "SCHED_NOT_FOUND": true, "SCHED_BUSY": true, "SCHED_EMPTY": true,
	"TASKS_NOT_FOUND": true, "TASKS_BAD_TRIGGER": true, "TASKS_BAD_GRANT": true,
	"TASKS_STORAGE_ERROR": true, "TASKS_IMAGE_UNAVAILABLE": true,
	"CONNECTIONS_NOT_FOUND": true, "CONNECTIONS_NEEDS_LOGIN": true, "CONNECTIONS_UNAVAILABLE": true,
	"CONNECTIONS_BAD_PARAMS": true, "CONNECTIONS_FAILED": true, "CONNECTIONS_DUPLICATE": true,
}

// ErrorCode：knowledgeErrorCode(prefix, err)；没声明的返回 ""
func ErrorCode(prefix string, err error) string {
	var code string
	var kb *knowledge.KbError
	var me *memory.MemError
	var se *schedule.SchedError
	var te *tasks.TriggerError
	var ge *tasks.GrantError
	var he *tasks.HandoffError
	switch {
	case errors.As(err, &te):
		code = te.Code()
	case errors.As(err, &ge):
		code = ge.Code()
	case errors.As(err, &he):
		code = he.Code
	case errors.As(err, &kb):
		code = kb.Code
	case errors.As(err, &me):
		code = me.Code
	case errors.As(err, &se):
		code = se.Code
	default:
		return ""
	}
	m := prefix + "_" + strings.ReplaceAll(strings.ToUpper(code), "-", "_")
	if Declared[m] {
		return m
	}
	return ""
}

func mapDomainError(prefix string, err error) error {
	if err == nil {
		return nil
	}
	if prefix == "CONNECTIONS" {
		var ce *connections.Error
		if errors.As(err, &ce) {
			code := "CONNECTIONS_" + strings.ToUpper(ce.Code)
			if Declared[code] {
				return &contract.Error{Code: code, Message: ce.Msg}
			}
		}
		return err
	}
	if c := ErrorCode(prefix, err); c != "" {
		return &contract.Error{Code: c, Message: err.Error()}
	}
	return err
}

// Services：在调用时读取，缺了报 UNAVAILABLE（need()）
type Services struct {
	KB    func() *knowledge.Service
	Mem   func() *memory.Service
	Sched func() *schedule.Service
	Local func() *local.Service
	Hub   func() *local.Hub
	Ext   func() *extensions.Service
	Tasks func() *tasks.Service
	Conns func() *connections.Service
	// ApplyWorktree：tasks.applyWorktree 的实际拷贝（main 里接 delegate.ApplyWorktreeToMain + broker 写授权）
	ApplyWorktree func(iso tasks.CliIsolation, files []string, title string) tasks.WorktreeApply
	// AbortChatReq / ResolveWorkspace：tasks.handoffFromChat 中止当前流并解析会话项目工作区
	AbortChatReq     func(reqID string)
	ResolveWorkspace func(projectID any) (cwd string, paths []string)
	// ManagedHandoff：来源会话由内核托管（单写者）时，由内核把「用户目标 + 任务卡」两条记录写进会话
	// （先预留空闲会话再调 create 建任务，忙则不建）；handled=false 表示不是托管会话，照旧由视图写
	ManagedHandoff ManagedHandoffFunc
}

// ManagedHandoffFunc：见 Services.ManagedHandoff。create 的错误原样返回；created 表示 create 已建好任务
type ManagedHandoffFunc func(convID, messageID, userGoal, replyText string, create func() (string, error)) (taskID string, created, handled bool, err error)

func unavailable(name string) error {
	return &contract.Error{Code: "UNAVAILABLE", Message: "Service '" + name + "' is not available"}
}

func need[T any](f func() *T, name string) (*T, error) {
	if f == nil {
		return nil, unavailable(name)
	}
	v := f()
	if v == nil {
		return nil, unavailable(name)
	}
	return v, nil
}

func badInput(err error) error {
	return &contract.Error{Code: "BAD_INPUT", Message: err.Error()}
}

func derefStr(p *string) string {
	if p == nil {
		return ""
	}
	return *p
}

// callSvc 包装服务获取，直接返回强类型 Out（无 Transcode）。
func callSvc[S, In, Out any](get func() *S, svcName string, fn func(context.Context, *S, In) (Out, error)) func(context.Context, contract.Caller, In) (Out, error) {
	return func(ctx context.Context, _ contract.Caller, in In) (Out, error) {
		var zero Out
		s, err := need(get, svcName)
		if err != nil {
			return zero, err
		}
		return fn(ctx, s, in)
	}
}

// callMappedSvc 包装返回 (Res, error) 的服务方法，执行领域错误映射并用 contract.Transcode 转为 Out。
func callMappedSvc[S, In, Out, Res any](get func() *S, svcName, errPrefix string, fn func(context.Context, *S, In) (Res, error)) func(context.Context, contract.Caller, In) (Out, error) {
	return func(ctx context.Context, _ contract.Caller, in In) (Out, error) {
		var zero Out
		s, err := need(get, svcName)
		if err != nil {
			return zero, err
		}
		res, err := fn(ctx, s, in)
		if err != nil {
			if errPrefix != "" {
				return zero, mapDomainError(errPrefix, err)
			}
			return zero, err
		}
		return contract.Transcode[Out](res)
	}
}

// callPureSvc 包装无 error 返回值的服务方法，并用 contract.Transcode 转为 Out。
func callPureSvc[S, In, Out, Res any](get func() *S, svcName string, fn func(context.Context, *S, In) Res) func(context.Context, contract.Caller, In) (Out, error) {
	return callMappedSvc[S, In, Out, Res](get, svcName, "", func(ctx context.Context, s *S, in In) (Res, error) {
		return fn(ctx, s, in), nil
	})
}

// callSliceSvc 包装返回切片的服务方法，并保证输出为非 nil 切片。
func callSliceSvc[S, In, Item, Res any](get func() *S, svcName string, fn func(context.Context, *S, In) ([]Res, error)) func(context.Context, contract.Caller, In) ([]Item, error) {
	return func(ctx context.Context, _ contract.Caller, in In) ([]Item, error) {
		s, err := need(get, svcName)
		if err != nil {
			return nil, err
		}
		res, err := fn(ctx, s, in)
		if err != nil {
			return nil, err
		}
		out, err := contract.Transcode[[]Item](res)
		if err != nil {
			return nil, err
		}
		return contract.NonNilSlice(out), nil
	}
}

// callSlicePureSvc 包装无 error 返回的切片服务方法，并保证输出为非 nil 切片。
func callSlicePureSvc[S, In, Item, Res any](get func() *S, svcName string, fn func(context.Context, *S, In) []Res) func(context.Context, contract.Caller, In) ([]Item, error) {
	return callSliceSvc[S, In, Item, Res](get, svcName, func(ctx context.Context, s *S, in In) ([]Res, error) {
		return fn(ctx, s, in), nil
	})
}

func sliceUTF16(s string, n int) string {
	if len(s) <= n { // 字节数 ≤ n 时 UTF-16 长度必然 ≤ n
		return s
	}
	return deps.Slice0(s, n)
}

func kbSettingsPatch(in gen.KbSetSettingsInput) map[string]any {
	p := map[string]any{}
	if in.Embed != nil {
		m := map[string]any{}
		if in.Embed.Enabled != nil {
			m["enabled"] = *in.Embed.Enabled
		}
		if in.Embed.ProviderId != nil {
			m["providerId"] = *in.Embed.ProviderId
		}
		if in.Embed.Model != nil {
			m["model"] = *in.Embed.Model
		}
		p["embed"] = m
	}
	if in.Rerank != nil {
		m := map[string]any{}
		if in.Rerank.Enabled != nil {
			m["enabled"] = *in.Rerank.Enabled
		}
		if in.Rerank.ProviderId != nil {
			m["providerId"] = *in.Rerank.ProviderId
		}
		if in.Rerank.Model != nil {
			m["model"] = *in.Rerank.Model
		}
		p["rerank"] = m
	}
	if in.Ocr != nil {
		m := map[string]any{}
		if in.Ocr.Enabled != nil {
			m["enabled"] = *in.Ocr.Enabled
		}
		if in.Ocr.Langs != nil {
			langs := make([]any, len(in.Ocr.Langs))
			for i, l := range in.Ocr.Langs {
				langs[i] = l
			}
			m["langs"] = langs
		}
		p["ocr"] = m
	}
	if in.CloudConsent != nil {
		cc := make([]any, len(in.CloudConsent))
		for i, c := range in.CloudConsent {
			cc[i] = c
		}
		p["cloudConsent"] = cc
	}
	if in.TopK != nil {
		p["topK"] = *in.TopK
	}
	if in.CliEnabled != nil {
		p["cliEnabled"] = *in.CliEnabled
	}
	return p
}

func memSettingsPatch(in gen.MemSetSettingsInput) map[string]any {
	p := map[string]any{}
	if in.Enabled != nil {
		p["enabled"] = *in.Enabled
	}
	if in.AutoSummarize != nil {
		p["autoSummarize"] = *in.AutoSummarize
	}
	if in.Recall != nil {
		p["recall"] = *in.Recall
	}
	if in.TopK != nil {
		p["topK"] = *in.TopK
	}
	if in.MinMessages != nil {
		p["minMessages"] = *in.MinMessages
	}
	if in.CliEnabled != nil {
		p["cliEnabled"] = *in.CliEnabled
	}
	return p
}

func mcpUpsertMap(in gen.ExtMcpUpsertInput) map[string]any {
	p := map[string]any{}
	if in.Id != nil {
		p["id"] = *in.Id
	}
	if in.Name != nil {
		p["name"] = *in.Name
	}
	if in.Transport != nil {
		p["transport"] = string(*in.Transport)
	}
	if in.Command != nil {
		p["command"] = *in.Command
	}
	if in.Args != nil {
		args := make([]any, len(in.Args))
		for i, a := range in.Args {
			args[i] = a
		}
		p["args"] = args
	}
	if in.Url != nil {
		p["url"] = *in.Url
	}
	if in.Env != nil {
		env := make(map[string]any, len(in.Env))
		for k, v := range in.Env {
			env[k] = v
		}
		p["env"] = env
	}
	if in.Headers != nil {
		headers := make(map[string]any, len(in.Headers))
		for k, v := range in.Headers {
			headers[k] = v
		}
		p["headers"] = headers
	}
	if in.OauthClientId != nil {
		p["oauthClientId"] = *in.OauthClientId
	}
	if in.Enabled != nil {
		p["enabled"] = *in.Enabled
	}
	if in.Trust != nil {
		p["trust"] = string(*in.Trust)
	}
	return p
}

// Install：把 114 个过程经 contract.CallTyped 挂到 Router（在 procs.Install 之前调用）
func Install(r *contract.Router, sv Services) int {
	before := len(r.Registered())
	registerKnowledgeCore(r, sv)
	registerTasks(r, sv)
	registerConnections(r, sv)
	return len(r.Registered()) - before
}

func registerKnowledgeCore(r *contract.Router, sv Services) {
	// ---------- kb (17) ----------
	contract.CallTyped(r, gen.ProcKbState, callPureSvc[knowledge.Service, gen.KbStateInputT, gen.KbStateOutputT](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, _ gen.KbStateInputT) knowledge.KbState {
		return s.State()
	}))
	contract.CallTyped(r, gen.ProcKbDocs, callSlicePureSvc[knowledge.Service, gen.KbDocsInputT, gen.KbDocsOutputItem](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, in gen.KbDocsInputT) []knowledge.DocRow {
		return s.Docs(in.SourceId, derefStr(in.Filter))
	}))
	contract.CallTyped(r, gen.ProcKbAddFolder, callMappedSvc[knowledge.Service, gen.KbAddFolderInputT, gen.KbAddFolderOutputT](sv.KB, "kb", "KB", func(ctx context.Context, s *knowledge.Service, _ gen.KbAddFolderInputT) (*knowledge.KbSource, error) {
		return s.AddFolder(ctx)
	}))
	contract.CallTyped(r, gen.ProcKbRemoveSource, callSvc[knowledge.Service, gen.KbRemoveSourceInputT, gen.KbRemoveSourceOutputT](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, in gen.KbRemoveSourceInputT) (bool, error) {
		return s.RemoveSource(in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcKbToggleSource, callSvc[knowledge.Service, gen.KbToggleSourceInputT, gen.KbToggleSourceOutputT](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, in gen.KbToggleSourceInputT) (bool, error) {
		return s.SetSourceEnabled(in.Id, in.Enabled), nil
	}))
	contract.CallTyped(r, gen.ProcKbSetSettings, callPureSvc[knowledge.Service, gen.KbSetSettingsInputT, gen.KbSetSettingsOutputT](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, in gen.KbSetSettingsInputT) knowledge.KbSettings {
		return s.SetSettings(kbSettingsPatch(in))
	}))
	contract.CallTyped(r, gen.ProcKbConsentCloud, callSvc[knowledge.Service, gen.KbConsentCloudInputT, gen.KbConsentCloudOutputT](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, in gen.KbConsentCloudInputT) (bool, error) {
		return s.ConsentCloud(in.ProviderId), nil
	}))
	contract.CallTyped(r, gen.ProcKbTest, callPureSvc[knowledge.Service, gen.KbTestInputT, gen.KbTestOutputT](sv.KB, "kb", func(ctx context.Context, s *knowledge.Service, in gen.KbTestInputT) knowledge.OkMsg {
		return s.TestEndpoint(ctx, string(in.Kind))
	}))
	contract.CallTyped(r, gen.ProcKbReindex, callPureSvc[knowledge.Service, gen.KbReindexInputT, gen.KbReindexOutputT](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, in gen.KbReindexInputT) knowledge.KbProgress {
		return s.StartReindex(in.Force != nil && *in.Force)
	}))
	contract.CallTyped(r, gen.ProcKbCancel, callSvc[knowledge.Service, gen.KbCancelInputT, gen.KbCancelOutputT](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, _ gen.KbCancelInputT) (bool, error) {
		return s.CancelIndex(), nil
	}))
	contract.CallTyped(r, gen.ProcKbClear, callSvc[knowledge.Service, gen.KbClearInputT, gen.KbClearOutputT](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, _ gen.KbClearInputT) (bool, error) {
		return s.Clear(), nil
	}))
	contract.CallTyped(r, gen.ProcKbSearch, callPureSvc[knowledge.Service, gen.KbSearchInputT, gen.KbSearchOutputT](sv.KB, "kb", func(ctx context.Context, s *knowledge.Service, in gen.KbSearchInputT) knowledge.SearchResult {
		return s.Search(ctx, in.Q, 0)
	}))
	contract.CallTyped(r, gen.ProcKbAsk, callMappedSvc[knowledge.Service, gen.KbAskInputT, gen.KbAskOutputT](sv.KB, "kb", "KB", func(ctx context.Context, s *knowledge.Service, in gen.KbAskInputT) (knowledge.AskResult, error) {
		hist := make([]any, len(in.History))
		for i, h := range in.History {
			hist[i] = map[string]any{"role": h.Role, "content": h.Content}
		}
		return s.AskFromView(ctx, in.Q, hist)
	}))
	contract.CallTyped(r, gen.ProcKbOpen, callPureSvc[knowledge.Service, gen.KbOpenInputT, gen.KbOpenOutputT](sv.KB, "kb", func(ctx context.Context, s *knowledge.Service, in gen.KbOpenInputT) knowledge.OkErr {
		how := "open"
		if in.How != nil && *in.How != "" {
			how = string(*in.How)
		}
		return s.Open(ctx, in.DocId, how)
	}))
	contract.CallTyped(r, gen.ProcKbOcrDownload, callPureSvc[knowledge.Service, gen.KbOcrDownloadInputT, gen.KbOcrDownloadOutputT](sv.KB, "kb", func(ctx context.Context, s *knowledge.Service, in gen.KbOcrDownloadInputT) knowledge.OkErr {
		return s.DownloadOcr(ctx, in.Id)
	}))
	contract.CallTyped(r, gen.ProcKbOcrCancel, callSvc[knowledge.Service, gen.KbOcrCancelInputT, gen.KbOcrCancelOutputT](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, in gen.KbOcrCancelInputT) (bool, error) {
		return s.CancelOcr(in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcKbOcrRemove, callSvc[knowledge.Service, gen.KbOcrRemoveInputT, gen.KbOcrRemoveOutputT](sv.KB, "kb", func(_ context.Context, s *knowledge.Service, in gen.KbOcrRemoveInputT) (bool, error) {
		return s.RemoveOcr(in.Id), nil
	}))

	// ---------- mem (16) ----------
	contract.CallTyped(r, gen.ProcMemState, callPureSvc[memory.Service, gen.MemStateInputT, gen.MemStateOutputT](sv.Mem, "mem", func(_ context.Context, s *memory.Service, _ gen.MemStateInputT) memory.State {
		return s.State()
	}))
	contract.CallTyped(r, gen.ProcMemList, callPureSvc[memory.Service, gen.MemListInputT, gen.MemListOutputT](sv.Mem, "mem", func(_ context.Context, s *memory.Service, in gen.MemListInputT) memory.ListResult {
		return s.List(derefStr(in.Filter))
	}))
	contract.CallTyped(r, gen.ProcMemSetSettings, callPureSvc[memory.Service, gen.MemSetSettingsInputT, gen.MemSetSettingsOutputT](sv.Mem, "mem", func(_ context.Context, s *memory.Service, in gen.MemSetSettingsInputT) memory.Settings {
		return s.SetSettings(memSettingsPatch(in))
	}))
	contract.CallTyped(r, gen.ProcMemPersona, callSvc[memory.Service, gen.MemPersonaInputT, gen.MemPersonaOutputT](sv.Mem, "mem", func(_ context.Context, s *memory.Service, _ gen.MemPersonaInputT) (string, error) {
		return s.Persona(), nil
	}))
	contract.CallTyped(r, gen.ProcMemSetPersona, callSvc[memory.Service, gen.MemSetPersonaInputT, gen.MemSetPersonaOutputT](sv.Mem, "mem", func(_ context.Context, s *memory.Service, in gen.MemSetPersonaInputT) (bool, error) {
		return s.SetPersona(in.Text)
	}))
	contract.CallTyped(r, gen.ProcMemOpenPersona, callSvc[memory.Service, gen.MemOpenPersonaInputT, gen.MemOpenPersonaOutputT](sv.Mem, "mem", func(_ context.Context, s *memory.Service, _ gen.MemOpenPersonaInputT) (bool, error) {
		return s.OpenPersona()
	}))
	contract.CallTyped(r, gen.ProcMemIngest, callMappedSvc[memory.Service, gen.MemIngestInputT, gen.MemIngestOutputT](sv.Mem, "mem", "MEM", func(ctx context.Context, s *memory.Service, in gen.MemIngestInputT) (memory.IngestResult, error) {
		msgs := make([]any, len(in.Messages))
		for i, m := range in.Messages {
			msgs[i] = map[string]any{"role": m.Role, "content": m.Content}
		}
		return s.IngestFromView(ctx, in.ConversationId, msgs, in.Force != nil && *in.Force)
	}))
	contract.CallTyped(r, gen.ProcMemContext, callPureSvc[memory.Service, gen.MemContextInputT, gen.MemContextOutputT](sv.Mem, "mem", func(ctx context.Context, s *memory.Service, in gen.MemContextInputT) memory.Context {
		return s.ContextExcluding(ctx, sliceUTF16(in.Q, 4000), in.Exclude)
	}))
	contract.CallTyped(r, gen.ProcMemUpdateEpisode, callMappedSvc[memory.Service, gen.MemUpdateEpisodeInputT, gen.MemUpdateEpisodeOutputT](sv.Mem, "mem", "MEM", func(ctx context.Context, s *memory.Service, in gen.MemUpdateEpisodeInputT) (memory.Episode, error) {
		patch := map[string]any{}
		if in.Patch.Title != nil {
			patch["title"] = *in.Patch.Title
		}
		if in.Patch.Summary != nil {
			patch["summary"] = *in.Patch.Summary
		}
		if in.Patch.Keywords != nil {
			kws := make([]any, len(in.Patch.Keywords))
			for i, k := range in.Patch.Keywords {
				kws[i] = k
			}
			patch["keywords"] = kws
		}
		if in.Patch.Pinned != nil {
			patch["pinned"] = *in.Patch.Pinned
		}
		return s.UpdateEpisode(ctx, in.Id, patch)
	}))
	contract.CallTyped(r, gen.ProcMemUpsertFact, callMappedSvc[memory.Service, gen.MemUpsertFactInputT, gen.MemUpsertFactOutputT](sv.Mem, "mem", "MEM", func(ctx context.Context, s *memory.Service, in gen.MemUpsertFactInputT) (memory.Fact, error) {
		p := map[string]any{}
		if in.Id != nil {
			p["id"] = *in.Id
		}
		if in.Kind != nil {
			p["kind"] = *in.Kind
		}
		if in.Text != nil {
			p["text"] = *in.Text
		}
		return s.UpsertFact(ctx, p)
	}))
	contract.CallTyped(r, gen.ProcMemRemove, callSvc[memory.Service, gen.MemRemoveInputT, gen.MemRemoveOutputT](sv.Mem, "mem", func(_ context.Context, s *memory.Service, in gen.MemRemoveInputT) (bool, error) {
		return s.Remove(string(in.Kind), in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcMemClear, callSvc[memory.Service, gen.MemClearInputT, gen.MemClearOutputT](sv.Mem, "mem", func(_ context.Context, s *memory.Service, _ gen.MemClearInputT) (bool, error) {
		return s.ClearAll(), nil
	}))
	contract.CallTyped(r, gen.ProcMemBackfill, callSvc[memory.Service, gen.MemBackfillInputT, gen.MemBackfillOutputT](sv.Mem, "mem", func(ctx context.Context, s *memory.Service, _ gen.MemBackfillInputT) (float64, error) {
		return float64(s.BackfillVectors(ctx)), nil
	}))
	contract.CallTyped(r, gen.ProcMemProfile, callPureSvc[memory.Service, gen.MemProfileInputT, gen.MemProfileOutputT](sv.Mem, "mem", func(_ context.Context, s *memory.Service, _ gen.MemProfileInputT) any {
		return s.Profile()
	}))
	contract.CallTyped(r, gen.ProcMemResetProfile, callSvc[memory.Service, gen.MemResetProfileInputT, gen.MemResetProfileOutputT](sv.Mem, "mem", func(ctx context.Context, s *memory.Service, _ gen.MemResetProfileInputT) (bool, error) {
		return s.ResetProfile(ctx)
	}))
	contract.CallTyped(r, gen.ProcMemExport, callMappedSvc[memory.Service, gen.MemExportInputT, gen.MemExportOutputT](sv.Mem, "mem", "", func(ctx context.Context, s *memory.Service, in gen.MemExportInputT) (memory.ExportResult, error) {
		return s.ExportToFile(ctx, string(in.Format))
	}))

	// ---------- sched (10) ----------
	contract.CallTyped(r, gen.ProcSchedState, callPureSvc[schedule.Service, gen.SchedStateInputT, gen.SchedStateOutputT](sv.Sched, "sched", func(_ context.Context, s *schedule.Service, _ gen.SchedStateInputT) schedule.State {
		return s.State()
	}))
	contract.CallTyped(r, gen.ProcSchedSetSettings, callPureSvc[schedule.Service, gen.SchedSetSettingsInputT, gen.SchedSetSettingsOutputT](sv.Sched, "sched", func(_ context.Context, s *schedule.Service, in gen.SchedSetSettingsInputT) schedule.SchedSettings {
		p := map[string]any{}
		if in.Quiet != nil {
			p["quiet"] = in.Quiet
		}
		if in.Proactive != nil {
			p["proactive"] = in.Proactive
		}
		return s.SetSettings(p)
	}))
	contract.CallTyped(r, gen.ProcSchedUpsertTask, callMappedSvc[schedule.Service, gen.SchedUpsertTaskInputT, gen.SchedUpsertTaskOutputT](sv.Sched, "sched", "SCHED", func(_ context.Context, s *schedule.Service, in gen.SchedUpsertTaskInputT) (schedule.SchedTask, error) {
		o := map[string]any{}
		if in.Id != nil {
			o["id"] = *in.Id
		}
		if in.Name != nil {
			o["name"] = *in.Name
		}
		if in.Prompt != nil {
			o["prompt"] = *in.Prompt
		}
		if in.Time != nil {
			o["time"] = *in.Time
		}
		if len(in.Repeat) > 0 {
			var rp any
			if err := json.Unmarshal(in.Repeat, &rp); err == nil {
				o["repeat"] = rp
			}
		}
		if in.Enabled != nil {
			o["enabled"] = *in.Enabled
		}
		if in.Template != nil {
			o["template"] = *in.Template
		}
		return s.UpsertTask(o)
	}))
	contract.CallTyped(r, gen.ProcSchedToggleTask, callSvc[schedule.Service, gen.SchedToggleTaskInputT, gen.SchedToggleTaskOutputT](sv.Sched, "sched", func(_ context.Context, s *schedule.Service, in gen.SchedToggleTaskInputT) (bool, error) {
		return s.SetTaskEnabled(in.Id, in.Enabled), nil
	}))
	contract.CallTyped(r, gen.ProcSchedRemoveTask, callSvc[schedule.Service, gen.SchedRemoveTaskInputT, gen.SchedRemoveTaskOutputT](sv.Sched, "sched", func(_ context.Context, s *schedule.Service, in gen.SchedRemoveTaskInputT) (bool, error) {
		return s.RemoveTask(in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcSchedRunTask, callMappedSvc[schedule.Service, gen.SchedRunTaskInputT, gen.SchedRunTaskOutputT](sv.Sched, "sched", "SCHED", func(ctx context.Context, s *schedule.Service, in gen.SchedRunTaskInputT) (schedule.TaskResult, error) {
		return s.RunTask(ctx, in.Id, schedule.RunOpts{Manual: true})
	}))
	contract.CallTyped(r, gen.ProcSchedResults, callSlicePureSvc[schedule.Service, gen.SchedResultsInputT, gen.SchedResultsOutputItem](sv.Sched, "sched", func(_ context.Context, s *schedule.Service, _ gen.SchedResultsInputT) []schedule.TaskResult {
		return s.Results()
	}))
	contract.CallTyped(r, gen.ProcSchedClearResults, callSvc[schedule.Service, gen.SchedClearResultsInputT, gen.SchedClearResultsOutputT](sv.Sched, "sched", func(_ context.Context, s *schedule.Service, _ gen.SchedClearResultsInputT) (bool, error) {
		return s.ClearResults(), nil
	}))
	contract.CallTyped(r, gen.ProcSchedProactiveNow, callSvc[schedule.Service, gen.SchedProactiveNowInputT, gen.SchedProactiveNowOutputT](sv.Sched, "sched", func(ctx context.Context, s *schedule.Service, _ gen.SchedProactiveNowInputT) (string, error) {
		res, err := s.ProactiveNow(ctx)
		if err != nil {
			return "", mapDomainError("SCHED", err)
		}
		return res, nil
	}))
	contract.CallTyped(r, gen.ProcSchedActivity, callSvc[schedule.Service, gen.SchedActivityInputT, gen.SchedActivityOutputT](sv.Sched, "sched", func(_ context.Context, s *schedule.Service, _ gen.SchedActivityInputT) (bool, error) {
		s.NoteActivity()
		return true, nil
	}))

	// ---------- local (14) ----------
	contract.CallTyped(r, gen.ProcLocalState, callPureSvc[local.Service, gen.LocalStateInputT, gen.LocalStateOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, _ gen.LocalStateInputT) local.State {
		return s.State()
	}))
	contract.CallTyped(r, gen.ProcLocalSetSettings, callPureSvc[local.Service, gen.LocalSetSettingsInputT, gen.LocalSetSettingsOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, in gen.LocalSetSettingsInputT) local.Settings {
		p := map[string]any{}
		if in.AutoStart != nil {
			p["autoStart"] = *in.AutoStart
		}
		if in.Threads != nil {
			p["threads"] = *in.Threads
		}
		if in.OllamaUrl != nil {
			p["ollamaUrl"] = *in.OllamaUrl
		}
		return s.SetSettings(p)
	}))
	contract.CallTyped(r, gen.ProcLocalDownload, callPureSvc[local.Service, gen.LocalDownloadInputT, gen.LocalDownloadOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, in gen.LocalDownloadInputT) local.Result {
		return s.Download(in.Id)
	}))
	contract.CallTyped(r, gen.ProcLocalDownloadRuntime, callPureSvc[local.Service, gen.LocalDownloadRuntimeInputT, gen.LocalDownloadRuntimeOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, _ gen.LocalDownloadRuntimeInputT) local.Result {
		return s.DownloadRuntime()
	}))
	contract.CallTyped(r, gen.ProcLocalCancel, callSvc[local.Service, gen.LocalCancelInputT, gen.LocalCancelOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, in gen.LocalCancelInputT) (bool, error) {
		return s.Cancel(in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcLocalRemove, callSvc[local.Service, gen.LocalRemoveInputT, gen.LocalRemoveOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, in gen.LocalRemoveInputT) (bool, error) {
		return s.Remove(in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcLocalRemoveRuntime, callSvc[local.Service, gen.LocalRemoveRuntimeInputT, gen.LocalRemoveRuntimeOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, _ gen.LocalRemoveRuntimeInputT) (bool, error) {
		return s.RemoveRuntime()
	}))
	contract.CallTyped(r, gen.ProcLocalStart, callMappedSvc[local.Service, gen.LocalStartInputT, gen.LocalStartOutputT](sv.Local, "localModels", "", func(_ context.Context, s *local.Service, in gen.LocalStartInputT) (local.StartResult, error) {
		return s.Start(in.Id)
	}))
	contract.CallTyped(r, gen.ProcLocalStop, callSvc[local.Service, gen.LocalStopInputT, gen.LocalStopOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, _ gen.LocalStopInputT) (bool, error) {
		return s.Stop(), nil
	}))
	contract.CallTyped(r, gen.ProcLocalUse, callSvc[local.Service, gen.LocalUseInputT, gen.LocalUseOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, _ gen.LocalUseInputT) (bool, error) {
		return s.UseAsChat()
	}))
	contract.CallTyped(r, gen.ProcLocalOffline, callSvc[local.Service, gen.LocalOfflineInputT, gen.LocalOfflineOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, in gen.LocalOfflineInputT) (bool, error) {
		return s.SetOffline(in.Enabled)
	}))
	contract.CallTyped(r, gen.ProcLocalOllamaList, callSliceSvc[local.Service, gen.LocalOllamaListInputT, gen.LocalOllamaListOutputItem](sv.Local, "localModels", func(_ context.Context, s *local.Service, _ gen.LocalOllamaListInputT) ([]local.OllamaModel, error) {
		return s.OllamaList()
	}))
	contract.CallTyped(r, gen.ProcLocalOllamaPull, callSvc[local.Service, gen.LocalOllamaPullInputT, gen.LocalOllamaPullOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, in gen.LocalOllamaPullInputT) (bool, error) {
		return s.OllamaPull(in.Name)
	}))
	contract.CallTyped(r, gen.ProcLocalOllamaDelete, callSvc[local.Service, gen.LocalOllamaDeleteInputT, gen.LocalOllamaDeleteOutputT](sv.Local, "localModels", func(_ context.Context, s *local.Service, in gen.LocalOllamaDeleteInputT) (bool, error) {
		return s.OllamaDelete(in.Name)
	}))

	// ---------- hub (1) ----------
	contract.CallTyped(r, gen.ProcHubExport, callMappedSvc[local.Hub, gen.HubExportInputT, gen.HubExportOutputT](sv.Hub, "localHub", "", func(ctx context.Context, s *local.Hub, in gen.HubExportInputT) (*local.ExportResult, error) {
		return s.ExportAll(ctx, local.ExportOpts{Include: in.Include, Conversations: in.Conversations})
	}))

	// ---------- ext (19) ----------
	contract.CallTyped(r, gen.ProcExtMcpList, callPureSvc[extensions.Service, gen.ExtMcpListInputT, gen.ExtMcpListOutputT](sv.Ext, "ext", func(_ context.Context, s *extensions.Service, _ gen.ExtMcpListInputT) map[string]any {
		return s.ListMcp()
	}))
	contract.CallTyped(r, gen.ProcExtMcpUpsert, callMappedSvc[extensions.Service, gen.ExtMcpUpsertInputT, gen.ExtMcpUpsertOutputT](sv.Ext, "ext", "", func(ctx context.Context, s *extensions.Service, in gen.ExtMcpUpsertInputT) (extensions.McpServerEntry, error) {
		return s.Upsert(ctx, mcpUpsertMap(in))
	}))
	contract.CallTyped(r, gen.ProcExtMcpRemove, callSvc[extensions.Service, gen.ExtMcpRemoveInputT, gen.ExtMcpRemoveOutputT](sv.Ext, "ext", func(ctx context.Context, s *extensions.Service, in gen.ExtMcpRemoveInputT) (bool, error) {
		return s.Remove(ctx, in.Id), nil
	}))
	contract.CallTyped(r, gen.ProcExtMcpToggle, callSvc[extensions.Service, gen.ExtMcpToggleInputT, gen.ExtMcpToggleOutputT](sv.Ext, "ext", func(ctx context.Context, s *extensions.Service, in gen.ExtMcpToggleInputT) (bool, error) {
		return s.Toggle(ctx, in.Id, in.Enabled), nil
	}))
	contract.CallTyped(r, gen.ProcExtMcpConnect, callMappedSvc[extensions.Service, gen.ExtMcpConnectInputT, gen.ExtMcpConnectOutputT](sv.Ext, "ext", "", func(ctx context.Context, s *extensions.Service, in gen.ExtMcpConnectInputT) (extensions.Live, error) {
		return s.Connect(ctx, in.Id)
	}))
	contract.CallTyped(r, gen.ProcExtMcpAuthorize, callMappedSvc[extensions.Service, gen.ExtMcpAuthorizeInputT, gen.ExtMcpAuthorizeOutputT](sv.Ext, "ext", "", func(_ context.Context, s *extensions.Service, in gen.ExtMcpAuthorizeInputT) (extensions.Live, error) {
		return s.Authorize(in.Id)
	}))
	contract.CallTyped(r, gen.ProcExtMcpClearAuthorization, callSvc[extensions.Service, gen.ExtMcpClearAuthorizationInputT, gen.ExtMcpClearAuthorizationOutputT](sv.Ext, "ext", func(ctx context.Context, s *extensions.Service, in gen.ExtMcpClearAuthorizationInputT) (bool, error) {
		return s.ClearAuthorization(ctx, in.Id)
	}))
	contract.CallTyped(r, gen.ProcExtMcpDisconnect, callSvc[extensions.Service, gen.ExtMcpDisconnectInputT, gen.ExtMcpDisconnectOutputT](sv.Ext, "ext", func(ctx context.Context, s *extensions.Service, in gen.ExtMcpDisconnectInputT) (any, error) {
		s.Disconnect(ctx, in.Id)
		return nil, nil // async () => undefined
	}))
	contract.CallTyped(r, gen.ProcExtMcpImport, callSliceSvc[extensions.Service, gen.ExtMcpImportInputT, gen.ExtMcpImportOutputItem](sv.Ext, "ext", func(_ context.Context, s *extensions.Service, in gen.ExtMcpImportInputT) ([]extensions.McpServerEntry, error) {
		return s.ImportJSON(in.Text)
	}))
	contract.CallTyped(r, gen.ProcExtSkillsList, callSlicePureSvc[extensions.Service, gen.ExtSkillsListInputT, gen.ExtSkillsListOutputItem](sv.Ext, "ext", func(_ context.Context, s *extensions.Service, _ gen.ExtSkillsListInputT) []extensions.SkillInfo {
		return s.ListSkills()
	}))
	contract.CallTyped(r, gen.ProcExtSkillGet, callMappedSvc[extensions.Service, gen.ExtSkillGetInputT, gen.ExtSkillGetOutputT](sv.Ext, "ext", "", func(_ context.Context, s *extensions.Service, in gen.ExtSkillGetInputT) (extensions.SkillDetail, error) {
		return s.GetSkill(in.Name)
	}))
	contract.CallTyped(r, gen.ProcExtSkillSave, callMappedSvc[extensions.Service, gen.ExtSkillSaveInputT, gen.ExtSkillSaveOutputT](sv.Ext, "ext", "", func(_ context.Context, s *extensions.Service, in gen.ExtSkillSaveInputT) (extensions.SkillMeta, error) {
		meta := extensions.SkillMeta{
			Name:        in.Meta.Name,
			Description: in.Meta.Description,
			Version:     derefStr(in.Meta.Version),
			License:     derefStr(in.Meta.License),
			Author:      derefStr(in.Meta.Author),
		}
		return s.SaveSkill(meta, in.Body, derefStr(in.OriginalName))
	}))
	contract.CallTyped(r, gen.ProcExtSkillRemove, callSvc[extensions.Service, gen.ExtSkillRemoveInputT, gen.ExtSkillRemoveOutputT](sv.Ext, "ext", func(_ context.Context, s *extensions.Service, in gen.ExtSkillRemoveInputT) (bool, error) {
		return s.RemoveSkill(in.Name)
	}))
	contract.CallTyped(r, gen.ProcExtSkillToggle, callSvc[extensions.Service, gen.ExtSkillToggleInputT, gen.ExtSkillToggleOutputT](sv.Ext, "ext", func(_ context.Context, s *extensions.Service, in gen.ExtSkillToggleInputT) (bool, error) {
		return s.ToggleSkill(in.Name, in.Enabled), nil
	}))
	contract.CallTyped(r, gen.ProcExtSkillImport, callMappedSvc[extensions.Service, gen.ExtSkillImportInputT, gen.ExtSkillImportOutputT](sv.Ext, "ext", "", func(ctx context.Context, s *extensions.Service, _ gen.ExtSkillImportInputT) (*extensions.SkillMeta, error) {
		return s.ImportSkillDialog(ctx)
	}))
	contract.CallTyped(r, gen.ProcExtSkillOpen, callSvc[extensions.Service, gen.ExtSkillOpenInputT, gen.ExtSkillOpenOutputT](sv.Ext, "ext", func(_ context.Context, s *extensions.Service, in gen.ExtSkillOpenInputT) (string, error) {
		return s.OpenSkill(derefStr(in.Name))
	}))
	contract.CallTyped(r, gen.ProcExtSkillsContext, callSvc[extensions.Service, gen.ExtSkillsContextInputT, gen.ExtSkillsContextOutputT](sv.Ext, "ext", func(_ context.Context, s *extensions.Service, _ gen.ExtSkillsContextInputT) (string, error) {
		return s.SkillsContext(), nil
	}))
	contract.CallTyped(r, gen.ProcExtMigrateScan, callMappedSvc[extensions.Service, gen.ExtMigrateScanInputT, gen.ExtMigrateScanOutputT](sv.Ext, "ext", "", func(ctx context.Context, s *extensions.Service, in gen.ExtMigrateScanInputT) (*deps.OrderedObject, error) {
		return s.MigrateScan(ctx, in.PickProject != nil && *in.PickProject, in.ClearProject != nil && *in.ClearProject)
	}))
	contract.CallTyped(r, gen.ProcExtMigrateImport, callPureSvc[extensions.Service, gen.ExtMigrateImportInputT, gen.ExtMigrateImportOutputT](sv.Ext, "ext", func(ctx context.Context, s *extensions.Service, in gen.ExtMigrateImportInputT) extensions.MigrateResult {
		items := make([]extensions.MigrateChoice, len(in.Items))
		for i, it := range in.Items {
			action := ""
			if it.Action != nil {
				action = string(*it.Action)
			}
			items[i] = extensions.MigrateChoice{Key: it.Key, Action: action}
		}
		return s.MigrateImport(ctx, items)
	}))
}
