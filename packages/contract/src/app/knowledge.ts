/**
 * D4 · 知识库 / 记忆 / 日程 / 本地模型 / 扩展（docs/development/architecture.md）。
 *
 * 本文件只属于 D4：过程、事件、业务错误码都在这里声明，`app/index.ts` 负责汇总。
 * 命名空间：kb、mem、sched、local、hub、ext（过程 / 事件名 `<命名空间>.<方法>`，驼峰，不用连字符）。
 *
 * 旧面（迁入后由收尾批次删除）：
 * - `ai:kb:*`、`ai:mem:*`、`ai:sched:*`
 * - `ai:local:*`（LocalModelService，通道名由 `ai:local:${ch}` 拼出）、`ai:hub:export`
 * - `ai:ext:*`（ExtensionsService，通道名由 `ai:ext:${ch}` 拼出）
 *
 * 旧通道都在 `window.aiIPC` 上（两个窗口都有），所以这里不写 `surfaces`。位置参数改成具名对象
 * （`ai:kb:toggle-source(id, enabled)` → `kb.toggleSource({ id, enabled })`）；原来就是一个对象的
 * 补丁（`set-settings`、`upsert-task` 等）直接作为入参。
 *
 * 约定见设计稿「P1b 实施约定」：zod schema 从现有类型写、只用可序列化值；
 * 读用 query、写用 mutation、进度流用 stream；只给一个窗口用的过程写 `surfaces`，
 * 原来要用户确认的写 `dangerous: true`。
 */

import { z } from 'zod';

import type { EventMap, ProcedureMap } from '../contract';

import {
  ChatTurn,
  HubExportResult,
  KbDocView,
  KbDownloadEvent,
  KbHit,
  KbProgress,
  KbSettings,
  KbSettingsPatch,
  KbSource,
  KbSourceRef,
  KbState,
  LocalProgressEvent,
  LocalSettings,
  LocalSettingsPatch,
  LocalState,
  McpList,
  McpLive,
  McpServerEntry,
  McpServerInput,
  MemEpisode,
  MemEpisodePatch,
  MemFact,
  MemFactInput,
  MemSettings,
  MemSettingsPatch,
  MemState,
  MemUsed,
  MigrateChoice,
  MigrateImportResult,
  MigrateScanResult,
  OkResult,
  OllamaModel,
  SchedSettings,
  SchedSettingsPatch,
  SchedState,
  SchedTask,
  SchedTaskInput,
  SkillDoc,
  SkillInfo,
  SkillMeta,
  TaskResult,
} from './knowledge/schemas';
import {
  TaskBudgetInput,
  TaskCmdResult,
  TaskCreateInput,
  TaskEventsView,
  TaskGrantInput,
  TaskJournalEntry,
  TaskListResult,
  TaskRecordView,
  TaskCategory,
  TaskPriority,
  TaskTrigger,
  TaskView,
  ConnectionAddGithubInput,
  ConnectionDetectResult,
  ConnectionView,
} from './knowledge/taskSchemas';

const none = z.void();
const id = z.object({ id: z.string() });
const name = z.object({ name: z.string() });
const ok = z.boolean();

/** 后台 Nomi 运行轨迹的一行：工具结果（tool / output / error，带 id、input、textAt）、思考（thinking）、插话（user）或收尾文字（done） */
const TaskTraceLine = z.looseObject({
  at: z.number().optional(),
  tool: z.string().optional(),
  id: z.string().optional(),
  input: z.string().optional(),
  output: z.string().optional(),
  error: z.string().optional(),
  startedAt: z.number().optional(),
  /** 发生时正文的字符下标（UTF-16），步骤按它插在正文中间 */
  textAt: z.number().optional(),
  /** 模型思考片段（按段汇总落盘） */
  thinking: z.string().optional(),
  /** 用户在侧栏里插的话 */
  user: z.string().optional(),
  done: z.string().optional(),
});

/** 正在跑的这次执行：写到一半的正文、思考与进行中的工具 */
const TaskLiveView = z.looseObject({
  attemptId: z.string(),
  text: z.string(),
  reasoning: z.string().optional(),
  tools: z.array(
    z.looseObject({
      id: z.string(),
      name: z.string(),
      input: z.string().optional(),
      at: z.number(),
      textAt: z.number(),
    }),
  ),
});

/** tasks.live 的事件：delta / reasoning（text）、tool（status start / done / error）、interject（text）、done（error） */
const TaskLiveEvent = z.looseObject({
  type: z.enum(['delta', 'reasoning', 'tool', 'interject', 'done']),
  text: z.string().optional(),
  id: z.string().optional(),
  name: z.string().optional(),
  tool: z.string().optional(),
  status: z.enum(['start', 'done', 'error']).optional(),
  input: z.string().optional(),
  output: z.string().optional(),
  error: z.string().optional(),
  at: z.number().optional(),
  startedAt: z.number().optional(),
  textAt: z.number().optional(),
});

export const knowledgeProcedures = {
  // ---------- kb：本地知识库（KnowledgeService） ----------
  'kb.state': { kind: 'query', input: none, output: KbState },
  'kb.docs': {
    kind: 'query',
    input: z.object({ sourceId: z.string(), filter: z.string().optional() }),
    output: z.array(KbDocView),
  },
  /** 主进程弹系统选择框；取消时为 null */
  'kb.addFolder': { kind: 'mutation', input: none, output: KbSource.nullable() },
  'kb.removeSource': { kind: 'mutation', input: id, output: ok },
  'kb.toggleSource': {
    kind: 'mutation',
    input: z.object({ id: z.string(), enabled: z.boolean() }),
    output: ok,
  },
  'kb.setSettings': { kind: 'mutation', input: KbSettingsPatch, output: KbSettings },
  /** 同意把文件片段发给云端 provider 做向量 / 重排 */
  'kb.consentCloud': {
    kind: 'mutation',
    input: z.object({ providerId: z.string() }),
    output: ok,
    dangerous: true,
  },
  'kb.test': {
    kind: 'mutation',
    input: z.object({ kind: z.enum(['embed', 'rerank']) }),
    output: z.looseObject({ ok: z.boolean(), message: z.string() }),
  },
  /** 后台开始重建索引，立即返回当前进度（之后的进度经 `kb.progress` 推送） */
  'kb.reindex': {
    kind: 'mutation',
    input: z.object({ force: z.boolean().optional() }),
    output: KbProgress,
  },
  'kb.cancel': { kind: 'mutation', input: none, output: ok },
  'kb.clear': { kind: 'mutation', input: none, output: ok },
  'kb.search': {
    kind: 'query',
    input: z.object({ q: z.string() }),
    output: z.looseObject({ hits: z.array(KbHit), mode: z.string() }),
  },
  'kb.ask': {
    kind: 'mutation',
    input: z.object({ q: z.string(), history: z.array(ChatTurn).optional() }),
    output: z.looseObject({
      answer: z.string(),
      sources: z.array(KbSourceRef),
      mode: z.string(),
    }),
  },
  'kb.open': {
    kind: 'mutation',
    input: z.object({ docId: z.string(), how: z.enum(['open', 'reveal']).optional() }),
    output: OkResult,
  },
  'kb.ocrDownload': { kind: 'mutation', input: id, output: OkResult },
  'kb.ocrCancel': { kind: 'mutation', input: id, output: ok },
  'kb.ocrRemove': { kind: 'mutation', input: id, output: ok },

  // ---------- mem：长期记忆（MemoryService） ----------
  'mem.state': { kind: 'query', input: none, output: MemState },
  'mem.list': {
    kind: 'query',
    input: z.object({ filter: z.string().optional() }),
    output: z.looseObject({ episodes: z.array(MemEpisode), facts: z.array(MemFact) }),
  },
  'mem.setSettings': { kind: 'mutation', input: MemSettingsPatch, output: MemSettings },
  'mem.persona': { kind: 'query', input: none, output: z.string() },
  'mem.setPersona': { kind: 'mutation', input: z.object({ text: z.string() }), output: ok },
  'mem.openPersona': { kind: 'mutation', input: none, output: ok },
  /** 摘要一段会话（新建 / 更新情节，或返回跳过原因） */
  'mem.ingest': {
    kind: 'mutation',
    input: z.object({
      conversationId: z.string(),
      messages: z.array(ChatTurn),
      force: z.boolean().optional(),
    }),
    output: z.looseObject({ episode: MemEpisode.optional(), skipped: z.string().optional() }),
  },
  /** 召回片段（注入对话 system） */
  'mem.context': {
    kind: 'query',
    /** exclude：这个会话里已经带给模型、还在上下文里的条目（上次返回的 ids），不再重复召回 */
    input: z.object({ q: z.string(), exclude: z.array(z.string()).optional() }),
    /** ids：text 里包含的条目（事实 / 对话记忆的 id，用户档案为 profile:<hash>） */
    output: z.looseObject({
      text: z.string(),
      used: z.array(MemUsed),
      ids: z.array(z.string()).optional(),
    }),
  },
  'mem.updateEpisode': {
    kind: 'mutation',
    input: z.object({ id: z.string(), patch: MemEpisodePatch }),
    output: MemEpisode,
  },
  'mem.upsertFact': { kind: 'mutation', input: MemFactInput, output: MemFact },
  'mem.remove': {
    kind: 'mutation',
    input: z.object({ kind: z.enum(['episode', 'fact']), id: z.string() }),
    output: ok,
  },
  'mem.clear': { kind: 'mutation', input: none, output: ok },
  /** 给缺向量的条目补向量，返回补了多少条 */
  'mem.backfill': { kind: 'mutation', input: none, output: z.number() },
  /** AI 门面的用户画像（没有时为 null） */
  'mem.profile': {
    kind: 'query',
    input: none,
    output: z.record(z.string(), z.unknown()).nullable(),
  },
  'mem.resetProfile': { kind: 'mutation', input: none, output: ok },
  /** 主进程弹保存对话框；取消时 `{ ok: false }` */
  'mem.export': {
    kind: 'mutation',
    input: z.object({ format: z.enum(['json', 'md']) }),
    output: z.looseObject({ ok: z.boolean(), path: z.string().optional() }),
  },

  // ---------- sched：主动日程（SchedulerService） ----------
  'sched.state': { kind: 'query', input: none, output: SchedState },
  'sched.setSettings': { kind: 'mutation', input: SchedSettingsPatch, output: SchedSettings },
  'sched.upsertTask': { kind: 'mutation', input: SchedTaskInput, output: SchedTask },
  'sched.toggleTask': {
    kind: 'mutation',
    input: z.object({ id: z.string(), enabled: z.boolean() }),
    output: ok,
  },
  'sched.removeTask': { kind: 'mutation', input: id, output: ok },
  /** 立即运行（手动） */
  'sched.runTask': { kind: 'mutation', input: id, output: TaskResult },
  'sched.results': { kind: 'query', input: none, output: z.array(TaskResult) },
  'sched.clearResults': { kind: 'mutation', input: none, output: ok },
  /** 立即主动搭话一次，返回说的话（没想到说什么时 SCHED_EMPTY） */
  'sched.proactiveNow': { kind: 'mutation', input: none, output: z.string() },
  /** 用户刚在对话里活动过（主动搭话据此避让） */
  'sched.activity': { kind: 'mutation', input: none, output: ok },

  // ---------- tasks：持续任务（TaskService，docs/features/scheduling-calendar.md） ----------
  /** 全部任务 + 旧的提醒 / 定时（只读并入任务页） */
  'tasks.list': { kind: 'query', input: none, output: TaskListResult },
  /** 任务与最近的执行；不存在时 null */
  'tasks.get': { kind: 'query', input: id, output: TaskRecordView.nullable() },
  /** 需要用户处理的任务（等你决定、待核对、待验收、失败、到期） */
  'tasks.inbox': { kind: 'query', input: none, output: z.array(TaskView) },
  /** 事件日志（状态变化、对外动作、投递），任务详情的历史 */
  'tasks.journal': { kind: 'query', input: id, output: z.array(TaskJournalEntry) },
  /**
   * 运行轨迹（工具名与截断后的输出、插话、收尾文字）。后台 Nomi 的子任务侧栏用它画成会话：
   * attempts 按时间先后列出每次执行（第一次是任务目标，cause = followup 的是用户在侧栏里的追问，note 是原话）；
   * live 是正在跑的那次写到一半的正文、思考与进行中的工具（没在跑时 null），之后的增量走 `tasks.live` 事件。
   * attemptId / lines 是最近一次执行的，给只看最近一次的调用方。
   */
  'tasks.trace': {
    kind: 'query',
    input: id,
    output: z.object({
      attemptId: z.string().nullable(),
      lines: z.array(TaskTraceLine),
      attempts: z
        .array(
          z.looseObject({
            attemptId: z.string(),
            cause: z.string(),
            note: z.string().optional(),
            status: z.string(),
            startedAt: z.number(),
            endedAt: z.number().optional(),
            lines: z.array(TaskTraceLine),
          }),
        )
        .optional(),
      live: TaskLiveView.nullable().optional(),
    }),
  },
  /**
   * 子任务侧栏里插话：后台任务正在跑时把这句话交给这次执行，下一步并进上下文（和主对话的插话一样）。
   * 没在跑、或这一步已经不收插入消息时 false，界面改成排队，做完后用 `tasks.followUp` 追问。
   */
  'tasks.steer': {
    kind: 'mutation',
    input: z.object({ id: z.string(), text: z.string().min(1).max(8000) }),
    output: z.boolean(),
  },
  /**
   * 子任务侧栏 / 任务详情里追问：上一次执行结束后带着这句话把同一件事再跑一次（支持 Nomi 与 CLI，结果照常写回来源对话；仅拒绝 notify）。
   * 可以只带图片（text 为空）；图片最多 8 张，base64（可带 data: 前缀）；updateGoal=true 时同步把补充调整并入长期目标。
   */
  'tasks.followUp': {
    kind: 'mutation',
    input: z.object({
      id: z.string(),
      text: z.string().max(8000),
      updateGoal: z.boolean().optional(),
      images: z
        .array(z.object({ mime: z.string(), data: z.string() }))
        .max(8)
        .optional(),
    }),
    output: TaskCmdResult,
  },
  /** 任务还在排队中（queued）时追加本次运行的补充要求或图片，保持队位不变 */
  'tasks.appendQueued': {
    kind: 'mutation',
    input: z.object({
      id: z.string(),
      text: z.string().max(8000),
      images: z
        .array(z.object({ mime: z.string(), data: z.string() }))
        .max(8)
        .optional(),
    }),
    output: TaskCmdResult,
  },
  /**
   * 将前台进行中的长程对话主动转入后台持续执行（生成 via=handoff 的后台任务）。
   * 只有后台接管成功后才中止前台这一轮；失败抛 TASKS_STORAGE_ERROR / TASKS_IMAGE_UNAVAILABLE，前台流保留。
   * reqId 是这一轮的来源轮次：同一轮重试复用同一个任务，重复点击只接管一次。
   * images 是这一轮已获准可读的原图（最多 8 张，base64，可带 data: 前缀）；后台首轮同样带上，读不到就失败。
   * 来源会话由内核托管（单写者，底座是 CLI / 托管 API）且没有 reqId 时（直接发后台任务），
   * 由内核把「用户目标 + 带 handoffTaskId 的回复」两条记录写进会话：messageId 是用户那条的 id 与幂等键
   * （同一 messageId 重试返回已记录的任务，不再新建）；会话正忙（流式中 / 切换中 / 待处理）抛 RUNTIME_BUSY，
   * 此时不建任务。非托管会话忽略 messageId，记录照旧由视图写。
   */
  'tasks.handoffFromChat': {
    kind: 'mutation',
    input: z.object({
      reqId: z.string().optional(),
      conversationId: z.string().min(1),
      messageId: z.string().min(1).max(256).optional(),
      projectId: z.string().optional(),
      title: z.string().max(200).optional(),
      userGoal: z.string().min(1).max(8000),
      partialContent: z.string().max(20000).optional(),
      progressSummary: z.string().max(8000).optional(),
      historyContext: z.string().max(12000).optional(),
      images: z
        .array(z.object({ mime: z.string(), data: z.string() }))
        .max(8)
        .optional(),
    }),
    output: TaskView,
  },
  /** 用户在表单或授权卡片上确认后创建 */
  'tasks.create': { kind: 'mutation', input: TaskCreateInput, output: TaskView, dangerous: true },
  /** 改标题、目标、完成标准、验收方式、触发器、预算（不改授权；收窄授权用 tasks.grant） */
  'tasks.update': {
    kind: 'mutation',
    input: z.object({
      id: z.string(),
      title: z.string().min(1).max(200).optional(),
      goal: z.string().min(1).max(8000).optional(),
      doneWhen: z.string().max(4000).optional(),
      acceptance: z.enum(['auto', 'user']).optional(),
      trigger: TaskTrigger.optional(),
      budget: TaskBudgetInput.optional(),
      /** null = 清除 */
      priority: TaskPriority.nullable().optional(),
      category: TaskCategory.nullable().optional(),
      model: z.string().max(300).nullable().optional(),
      reasoningEffort: z.string().max(64).nullable().optional(),
      source: z.enum(['local', 'official', 'thirdParty']).nullable().optional(),
      accountId: z.string().max(200).nullable().optional(),
      presetId: z.string().max(200).nullable().optional(),
    }),
    output: TaskView,
  },
  /** 重新授权：放宽 / 续期 / 收窄（新版本号） */
  'tasks.grant': {
    kind: 'mutation',
    input: z.object({ id: z.string(), grant: TaskGrantInput }),
    output: TaskCmdResult,
    dangerous: true,
  },
  'tasks.revoke': { kind: 'mutation', input: id, output: TaskCmdResult },
  'tasks.pause': { kind: 'mutation', input: id, output: TaskCmdResult },
  'tasks.resume': { kind: 'mutation', input: id, output: TaskCmdResult },
  /** 取消：停执行、保留成果 */
  'tasks.cancel': { kind: 'mutation', input: id, output: TaskCmdResult },
  'tasks.runNow': { kind: 'mutation', input: id, output: TaskCmdResult },
  /** 回应 waiting_user（批准 / 拒绝 / 补充信息） */
  'tasks.decide': {
    kind: 'mutation',
    input: z.object({
      id: z.string(),
      gen: z.number().int().optional(),
      requestId: z.string().optional(),
      approve: z.boolean(),
      input: z.string().max(8000).optional(),
    }),
    output: TaskCmdResult,
    dangerous: true,
  },
  'tasks.accept': { kind: 'mutation', input: id, output: TaskCmdResult },
  /** 退回并附意见：新开一次执行 */
  'tasks.reject': {
    kind: 'mutation',
    input: z.object({ id: z.string(), feedback: z.string().min(1).max(8000) }),
    output: TaskCmdResult,
  },
  /** 拒绝 / 取消 / 核对 / 归档与确认 */
  /** 核对重启前不确定的对外动作 */
  'tasks.reconcile': {
    kind: 'mutation',
    input: z.object({ id: z.string(), outcome: z.enum(['applied', 'not_applied', 'abandon']) }),
    output: TaskCmdResult,
  },
  /** 手动归档任务（折叠出活跃看板） */
  'tasks.archive': { kind: 'mutation', input: id, output: TaskCmdResult },
  /** 从已归档还原回活跃看板 */
  'tasks.unarchive': { kind: 'mutation', input: id, output: TaskCmdResult },
  /** 确认已知晓独立失败/过期任务（移出「需要你」） */
  'tasks.ack': { kind: 'mutation', input: id, output: TaskCmdResult },
  /** 一键归档所有已结束的一次性任务 */
  'tasks.archiveAllEnded': {
    kind: 'mutation',
    input: none,
    output: z.object({ archived: z.number().int() }),
  },
  /** 删除（只有结束的任务可以删） */
  'tasks.remove': { kind: 'mutation', input: id, output: ok },
  /** 事件任务：观察到的事件、最近一次拉取 */
  'tasks.events': { kind: 'query', input: id, output: TaskEventsView },
  /** 把观察到的事件开成一次执行 */
  'tasks.processObserved': { kind: 'mutation', input: id, output: TaskCmdResult },
  /** 忽略观察到的事件 */
  'tasks.clearObserved': { kind: 'mutation', input: id, output: ok },
  /** 只记录 ↔ 自动执行；改成自动执行是放宽授权 */
  'tasks.setMode': {
    kind: 'mutation',
    input: z.object({ id: z.string(), mode: z.enum(['observe', 'act']) }),
    output: TaskView.nullable(),
    dangerous: true,
  },
  /**
   * 验收卡片上的落地：worktree（别的分支做基线）里的改动少就拷回主工作区，改动多、冲突或授权外的文件
   * 提交到新分支 nomi/…（branch），之后拆掉 worktree。验收通过时没落地的也会自动落地
   */
  'tasks.applyWorktree': {
    kind: 'mutation',
    input: id,
    output: z
      .object({
        applied: z.array(z.string()),
        skipped: z.array(z.string()),
        conflicted: z.array(z.string()),
        denied: z.array(z.string()),
        branch: z.string().optional(),
      })
      .nullable(),
    dangerous: true,
  },

  // ---------- connections：应用与账号（ConnectionService，docs/features/scheduling-calendar.md） ----------
  /** 全部连接（不含任何密钥） */
  'connections.list': { kind: 'query', input: none, output: z.array(ConnectionView) },
  /** 检测本机可复用的登录（gh）：账号、权限范围、宽权限提示（不含令牌） */
  'connections.detect': {
    kind: 'query',
    input: z.object({ host: z.string().optional() }),
    output: ConnectionDetectResult,
  },
  /** 添加 GitHub 连接：复用本机 gh 登录，或粘贴令牌 */
  'connections.addGithub': {
    kind: 'mutation',
    input: ConnectionAddGithubInput,
    output: ConnectionView,
    dangerous: true,
  },
  /** 复核账号与权限（换了账号 / 登出了 → needs_login） */
  'connections.check': { kind: 'mutation', input: id, output: ConnectionView },
  /** gh 换了账号后改用当前账号（引用这条连接的任务授权随之撤销，需要重新授权） */
  'connections.rebind': { kind: 'mutation', input: id, output: ConnectionView, dangerous: true },
  'connections.remove': { kind: 'mutation', input: id, output: ok },

  // ---------- local：本机模型（LocalModelService） ----------
  'local.state': { kind: 'query', input: none, output: LocalState },
  'local.setSettings': { kind: 'mutation', input: LocalSettingsPatch, output: LocalSettings },
  'local.download': { kind: 'mutation', input: id, output: OkResult },
  'local.downloadRuntime': { kind: 'mutation', input: none, output: OkResult },
  'local.cancel': { kind: 'mutation', input: id, output: ok },
  'local.remove': { kind: 'mutation', input: id, output: ok },
  'local.removeRuntime': { kind: 'mutation', input: none, output: ok },
  'local.start': {
    kind: 'mutation',
    input: id,
    output: z.looseObject({ baseURL: z.string(), providerId: z.string() }),
  },
  'local.stop': { kind: 'mutation', input: none, output: ok },
  /** 设为当前对话模型 */
  'local.use': { kind: 'mutation', input: none, output: ok },
  /** 离线模式（只用本地模型）：改的是隐私开关（同 desktop 的 local-only），返回改后的状态 */
  'local.offline': {
    kind: 'mutation',
    input: z.object({ enabled: z.boolean() }),
    output: ok,
    dangerous: true,
  },
  'local.ollamaList': { kind: 'query', input: none, output: z.array(OllamaModel) },
  'local.ollamaPull': { kind: 'mutation', input: name, output: ok },
  'local.ollamaDelete': { kind: 'mutation', input: name, output: ok },

  // ---------- hub：数据导出（LocalHubService） ----------
  /**
   * 主进程弹保存对话框，打包本地数据；取消时为 null。
   * `conversations` 是视图 localStorage 里的会话（不透明的 JSON，原样写进包）。
   */
  'hub.export': {
    kind: 'mutation',
    input: z.object({ include: z.array(z.string()), conversations: z.unknown().optional() }),
    output: HubExportResult.nullable(),
  },

  // ---------- ext：MCP 服务器 + 技能包（ExtensionsService） ----------
  /*
   * MCP 服务器的授权（「授予权限的过程写 dangerous」）：新建 / 修改决定了启动什么命令、连哪个地址、带哪些
   * 密钥，以及信任级别（`auto` = 工具调用不再确认）；启用 / 连接让 AI 能调用它的工具（连接时还会启动配置的
   * 命令）。这三个只接受受信调用者。删除、断开只收回能力；导入（JSON / 迁移）一律是 `ask`、默认不连，都不算。
   */
  'ext.mcpList': { kind: 'query', input: none, output: McpList },
  'ext.mcpUpsert': {
    kind: 'mutation',
    input: McpServerInput,
    output: McpServerEntry,
    dangerous: true,
  },
  'ext.mcpRemove': { kind: 'mutation', input: id, output: ok },
  'ext.mcpToggle': {
    kind: 'mutation',
    input: z.object({ id: z.string(), enabled: z.boolean() }),
    output: ok,
    dangerous: true,
  },
  'ext.mcpConnect': { kind: 'mutation', input: id, output: McpLive, dangerous: true },
  'ext.mcpDisconnect': { kind: 'mutation', input: id, output: z.void() },
  /** Native browser authorization grants remote MCP access. Credentials stay in the core. */
  'ext.mcpAuthorize': { kind: 'mutation', input: id, output: McpLive, dangerous: true },
  'ext.mcpClearAuthorization': { kind: 'mutation', input: id, output: ok },
  /** 从 JSON（其他客户端的 mcpServers 配置）导入，导入后默认不连 */
  'ext.mcpImport': {
    kind: 'mutation',
    input: z.object({ text: z.string() }),
    output: z.array(McpServerEntry),
  },
  'ext.skillsList': { kind: 'query', input: none, output: z.array(SkillInfo) },
  'ext.skillGet': { kind: 'query', input: name, output: SkillDoc },
  'ext.skillSave': {
    kind: 'mutation',
    input: z.object({ meta: SkillMeta, body: z.string(), originalName: z.string().optional() }),
    output: SkillMeta,
  },
  'ext.skillRemove': { kind: 'mutation', input: name, output: ok },
  'ext.skillToggle': {
    kind: 'mutation',
    input: z.object({ name: z.string(), enabled: z.boolean() }),
    output: ok,
  },
  /** 主进程弹选择文件夹；取消时为 null */
  'ext.skillImport': { kind: 'mutation', input: none, output: SkillMeta.nullable() },
  /** 在系统文件管理器里打开技能目录（不给名字 = 技能根目录）；返回系统的错误信息（成功为空串） */
  'ext.skillOpen': {
    kind: 'mutation',
    input: z.object({ name: z.string().optional() }),
    output: z.string(),
  },
  /** 注入对话 system 的技能目录 */
  'ext.skillsContext': { kind: 'query', input: none, output: z.string() },
  /** 扫描 Claude Code / Codex 里可导入的 MCP 与技能；`pickProject` 时主进程弹选择文件夹 */
  'ext.migrateScan': {
    kind: 'mutation',
    input: z.object({
      pickProject: z.boolean().optional(),
      clearProject: z.boolean().optional(),
    }),
    output: MigrateScanResult,
  },
  'ext.migrateImport': {
    kind: 'mutation',
    input: z.object({ items: z.array(MigrateChoice) }),
    output: MigrateImportResult,
  },
} as const satisfies ProcedureMap;

export const knowledgeEvents = {
  /** 知识库来源 / 设置 / 索引变了（payload 恒为 null，收到后重新拉 `kb.state`） */
  'kb.changed': z.null(),
  /** 索引进度 */
  'kb.progress': KbProgress,
  /** OCR 语言包下载进度（phase：start / progress / done / error 等） */
  'kb.download': KbDownloadEvent,
  'mem.changed': z.null(),
  /** 正在摘要的会话 */
  'mem.status': z.looseObject({ busy: z.array(z.string()) }),
  'sched.changed': z.null(),
  /** 任务跑完（到点 / 补跑 / 手动） */
  'sched.result': TaskResult,
  /** 主动搭话 */
  'sched.proactive': z.looseObject({ text: z.string(), at: z.number() }),
  /** 任务或它的执行变了 */
  'tasks.changed': z.object({ id: z.string() }),
  /** 后台任务正在跑的这次执行的实时事件（正文增量、思考、工具开始 / 结束、插话、结束），子任务侧栏用 */
  'tasks.live': z.object({ id: z.string(), attemptId: z.string(), event: TaskLiveEvent }),
  'connections.changed': z.null(),
  'local.changed': z.null(),
  /** 模型 / 运行时下载、Ollama 拉取的进度 */
  'local.progress': LocalProgressEvent,
  'ext.changed': z.null(),
} as const satisfies EventMap;

/**
 * 业务错误码（UPPER_SNAKE_CASE，不得与其他域重名）；处理函数用 `ctx.fail(code, message)` 抛出。
 * 来自服务的 `KbError` / `MemError` / `SchedError`：旧码加前缀转大写（`not-found` → `MEM_NOT_FOUND`）。
 */
export const knowledgeErrors = [
  'KB_DENIED',
  'KB_EMPTY',
  'KB_LOCAL_ONLY',
  'KB_USER_DENIED',
  'KB_OCR_MISSING',
  'MEM_BAD_SUMMARY',
  'MEM_SUMMARIZE_FAILED',
  'MEM_NOT_FOUND',
  'MEM_EMPTY',
  'SCHED_INVALID',
  'SCHED_NOT_FOUND',
  'SCHED_BUSY',
  'SCHED_EMPTY',
  'TASKS_NOT_FOUND',
  'TASKS_BAD_TRIGGER',
  'TASKS_BAD_GRANT',
  'TASKS_STORAGE_ERROR',
  'TASKS_IMAGE_UNAVAILABLE',
  'CONNECTIONS_NOT_FOUND',
  'CONNECTIONS_NEEDS_LOGIN',
  'CONNECTIONS_UNAVAILABLE',
  'CONNECTIONS_BAD_PARAMS',
  'CONNECTIONS_FAILED',
  'CONNECTIONS_DUPLICATE',
] as const satisfies readonly string[];

export type KnowledgeProcedureName = keyof typeof knowledgeProcedures & string;
export type KnowledgeEventName = keyof typeof knowledgeEvents & string;
