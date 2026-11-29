/**
 * Agents 会话的「工具轨迹」模型（纯函数，无 React）：
 * 事件流（tool / thinking）→ 工具调用 → 时间线条目（单行 / 分组 / 子代理 / 思考）。
 * 分类、摘要、分组规则拆分在 `./toolTrace/*`，此处作为统一对外入口。
 */
export { parseJsonObject as parseInput, shortPath } from './focusSummary';
export {
  extractPlanFromTodoTool,
  normalizePlanEntries,
  normalizePlanPriority,
  normalizePlanStatus,
} from './planExtract';
export {
  baseToolName,
  bucketOf,
  classifyTool,
  commandOf,
  describeCall,
  type CallDescription,
} from './toolTrace/classify';
export {
  DIFF_CACHE_MAX,
  DIFF_CACHE_MAX_CHARS,
  diffsOf,
  diffStats,
  type FileDiff,
} from './toolTrace/diff';
export {
  closeOpenCalls,
  entriesFromLegacyTools,
  generatedImagesInTrace,
  reduceTrace,
  reduceTraceCached,
  settleTrace,
} from './toolTrace/reduce';
export {
  buildTimeline,
  callDuration,
  formatDuration,
  groupDuration,
  groupStats,
  groupTitle,
  hasRunning,
  type GroupStats,
} from './toolTrace/timeline';
export type {
  Bucket,
  CallStatus,
  TimelineItem,
  ToolCall,
  ToolKind,
  TraceEntry,
} from './toolTrace/types';
