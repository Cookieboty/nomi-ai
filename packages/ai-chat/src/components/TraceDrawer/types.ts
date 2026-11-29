/**
 * TraceDrawer 共享领域类型定义（纯类型，无运行时依赖）：
 * 统一服务于模型构建、请求匹配、子代理展开、查询过滤、布局与模型指纹审计。
 */
import type { DelegateResult } from '../../services/delegateClient';
import type { HarnessBackend, HarnessTraceEvent, HarnessUsage } from '../../services/harnessClient';
import type {
  QualityFingerprint,
  QualityOutcome,
  QualityRequestItem,
} from '../../services/qualityClient';
import type { Attempt, JournalEntry } from '../../services/tasksClient';
import type { ConvMessage } from '../../types/conversation';
import type { EndpointKey } from '../../utils/endpointBadge';
import type { LiveAgent } from '../../utils/liveState';
import type { Bucket, ToolCall, ToolKind } from '../../utils/toolTrace';

export type ModelAuditVerdict = 'verified' | 'suspect' | 'mismatch' | 'unverified';
export type AuditEvidenceStatus = 'pass' | 'warn' | 'fail' | 'info';

export interface AuditEvidence {
  id: string;
  status: AuditEvidenceStatus;
  category: 'model' | 'fingerprint' | 'header' | 'responseId' | 'signature' | 'quality';
  message: string;
}

export interface RequestModelAudit {
  reqId: string;
  traceId?: string;
  turnId?: string;
  ts: number;
  layer: 'gateway' | 'cli';
  requestedModel: string;
  upstreamModel?: string;
  observedModel?: string;
  expectedVendor: string | null;
  observedVendor: string | null;
  providerName?: string;
  wire?: string;
  ingress?: string;
  mode?: 'passthrough' | 'convert';
  verdict: ModelAuditVerdict;
  evidences: AuditEvidence[];
  ttftMs?: number;
  endMs: number;
  tps?: number;
  cacheHitRate?: number;
  outcome: QualityOutcome;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  fingerprint?: QualityFingerprint;
}

export interface TurnModelAudit {
  turnId: string;
  verdict: ModelAuditVerdict;
  requestedModel?: string;
  observedModel?: string;
  switchedFromModel?: string;
  requestCount: number;
  okCount: number;
  avgTtftMs?: number;
  avgTps?: number;
  evidences: AuditEvidence[];
  /**
   * 请求级证据未能定论（unverified）时，仅凭回复消息记录得到的回退结论；
   * 不替代 verdict，只在总览里按较低证据强度补上。
   */
  historyVerdict?: ModelAuditVerdict;
}

export interface TraceModelSwitch {
  turnId: string;
  turnLabel: string;
  laneId: string;
  laneName: string;
  fromModel: string;
  toModel: string;
  at?: number;
}

export interface TraceModelSegment {
  id: string;
  laneId: string;
  modelKey: string;
  modelName: string;
  vendor: string | null;
  turnIds: string[];
  turnRangeLabel: string;
  verdict: ModelAuditVerdict;
  observedModels: string[];
  switchedFromModel?: string;
}

export interface TraceModelSummary {
  modelKey: string;
  modelName: string;
  vendor: string | null;
  turnCount: number;
  turnIds: string[];
  requestCount: number;
  okCount: number;
  failedCount: number;
  successRate?: number;
  avgTtftMs?: number;
  avgE2eMs?: number;
  avgTps?: number;
  cacheHitRate?: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  verdict: ModelAuditVerdict;
  anomalyCount: number;
  observedModels: string[];
}

export interface TraceModelAuditSummary {
  distinctModels: Array<{
    key: string;
    name: string;
    vendor: string | null;
    verdict: ModelAuditVerdict;
  }>;
  switchCount: number;
  /** 参与核验的请求数 */
  totalAuditedRequests: number;
  /** 参与核验的回合数：有请求证据的回合 + 仅靠回复消息历史回退、未被请求覆盖的回合 */
  totalAuditedTurns: number;
  /** 有请求证据且该回合模型名本身就不一致的请求数 */
  modelNameMismatchRequests: number;
  /** 仅靠历史回复证据、模型名不一致的回合数（没有响应头 / 指纹，证据强度低于请求级 mismatch） */
  historicalModelDiffTurns: number;
  verifiedCount: number;
  suspectCount: number;
  mismatchCount: number;
  unverifiedCount: number;
  overallVerdict: ModelAuditVerdict;
}

export interface TraceModelAnalysis {
  summary: TraceModelAuditSummary;
  switches: TraceModelSwitch[];
  segments: TraceModelSegment[];
  byModel: TraceModelSummary[];
  requestAudits: RequestModelAudit[];
  requestAuditsByReqId: Record<string, RequestModelAudit>;
  turnAuditsByTurnId: Record<string, TurnModelAudit>;
}

export type TraceScope = 'turn' | 'session' | 'task';

export type TraceNodeKind =
  | 'user'
  | 'thinking'
  | 'tool'
  | 'subagent'
  | 'reply'
  | 'request'
  | 'interject'
  | 'error'
  | 'status';

export type TraceNodeStatus = 'done' | 'running' | 'error' | 'stopped';

export interface TraceAgentLane {
  id: string;
  name: string;
  backend?: EndpointKey | null;
  kind: 'main' | 'nested' | 'delegate' | 'nomi-task' | 'task';
  parentLaneId?: string;
  tabId?: string;
  status: TraceNodeStatus;
  closed?: boolean;
  stepCount: number;
  durationMs?: number;
}

export interface TraceNode {
  id: string;
  kind: TraceNodeKind;
  laneId: string;
  turnId: string;
  depth: number;
  title: string;
  subtitle?: string;
  toolKind?: ToolKind;
  bucket?: Bucket;
  status: TraceNodeStatus;
  start?: number;
  end?: number;
  durationMs?: number;
  searchText: string;
  parentNodeId?: string;
  subagentLaneId?: string;
  childTurnIds?: string[];
  call?: ToolCall;
  req?: QualityRequestItem;
  text?: string;
  message?: ConvMessage;
  delegateResult?: DelegateResult;
  attempt?: Attempt;
  firstAt?: number;
}

export interface TraceWave {
  id: string;
  kind: 'single' | 'parallel';
  nodeIds: string[];
}

export interface TraceTurn {
  id: string;
  laneId: string;
  index: number;
  label: string;
  startedAt?: number;
  endedAt?: number;
  durationMs?: number;
  status: TraceNodeStatus;
  backend?: EndpointKey | null;
  model?: string;
  responseModel?: string;
  switchedFromModel?: string;
  modelAudit?: TurnModelAudit;
  usage?: HarnessUsage;
  nodeIds: string[];
  requestNodeIds: string[];
  waves: TraceWave[];
  triggerNote?: string;
}

export interface TraceStats {
  turns: number;
  thinkingCount: number;
  toolCount: number;
  subagentCount: number;
  failedCount: number;
  slowCount: number;
  requestCount: number;
  modelAnomalyCount: number;
  inputTokens: number;
  outputTokens: number;
  cacheReadTokens: number;
  hitRate?: number;
  costUsd?: number;
}

export interface TraceDocument {
  scope: TraceScope;
  title: string;
  subtitle?: string;
  from: number;
  to: number;
  lanes: TraceAgentLane[];
  lanesById: Record<string, TraceAgentLane>;
  turns: TraceTurn[];
  turnsById: Record<string, TraceTurn>;
  nodesById: Record<string, TraceNode>;
  orderedNodeIds: string[];
  rootTurnIds: string[];
  unassignedRequestIds: string[];
  stats: TraceStats;
  modelAnalysis: TraceModelAnalysis;
}

export interface SubTabPayload {
  tabId: string;
  title: string;
  backend: HarnessBackend;
  messages: readonly ConvMessage[];
  liveTrace?: readonly HarnessTraceEvent[];
  liveText?: string;
  running?: boolean;
  closed?: boolean;
}

export interface SubTaskPayload {
  taskId: string;
  title: string;
  executorKind: 'nomi' | 'cli' | 'notify';
  messages: readonly ConvMessage[];
  liveTrace?: readonly HarnessTraceEvent[];
  liveText?: string;
  liveStartedAt?: number;
  running?: boolean;
}

export interface BuildTraceDocumentInput {
  scope: TraceScope;
  title: string;
  subtitle?: string;
  mainLaneName: string;
  mainBackend?: EndpointKey | null;
  mainTabId?: string;
  messages: readonly ConvMessage[];
  liveTrace?: readonly HarnessTraceEvent[];
  liveText?: string;
  liveStartedAt?: number;
  liveAgents?: Record<string, LiveAgent>;
  requests?: readonly QualityRequestItem[];
  subTabs?: Readonly<Record<string, SubTabPayload>>;
  subTasks?: Readonly<Record<string, SubTaskPayload>>;
  delegateResults?: Readonly<Record<string, DelegateResult>>;
  tabLookupByCallId?: Readonly<Record<string, string>>;
  tabLookupByTaskId?: Readonly<Record<string, string>>;
  attempts?: readonly Attempt[];
  journal?: readonly JournalEntry[];
}
