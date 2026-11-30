/**
 * 时间线构建、同桶分组统计、标题与耗时格式化。
 */
import { t } from '@nomi-ai/ui';

import { extractFocusTextFromCall, isFocusToolName } from '../focusSummary';

import { bucketOf, classifyTool } from './classify';
import { diffsOf } from './diff';
import type { Bucket, TimelineItem, ToolCall, TraceEntry } from './types';

// ───────────────────────── 时间线 / 分组 ─────────────────────────

/**
 * 条目 → 时间线：
 * - 带 parentId 的调用归入对应子代理；
 * - 子代理独立成块；
 * - 连续同桶（探索 / 命令 / 编辑 / 其它）的 2 个及以上调用折叠成一组，单个调用保持单行；
 * - `live` 为 true 时，最后一条思考视为进行中。
 */
export function buildTimeline(
  entries: readonly TraceEntry[],
  live = false,
  /** 整轮结束时间（已结束的消息传入）：最后一段思考据此算出耗时 */
  endAt?: number,
  /** groupTools=false：Verbose 视图，每次工具调用单独成行，不合并成组 */
  opts: { groupTools?: boolean } = {},
): TimelineItem[] {
  const groupTools = opts.groupTools !== false;
  const subagents = new Map<string, ToolCall>();
  for (const e of entries)
    if (e.type === 'tool' && classifyTool(e.call.name) === 'subagent')
      subagents.set(e.call.id, e.call);

  const childrenOf = new Map<string, TraceEntry[]>();
  const top: TraceEntry[] = [];
  for (const e of entries) {
    const pid = e.type === 'tool' ? e.call.parentId : undefined;
    if (pid && subagents.has(pid) && pid !== (e.type === 'tool' ? e.call.id : '')) {
      const list = childrenOf.get(pid) ?? [];
      list.push(e);
      childrenOf.set(pid, list);
    } else top.push(e);
  }

  const build = (list: readonly TraceEntry[], isLive: boolean): TimelineItem[] => {
    const items: TimelineItem[] = [];
    let run: ToolCall[] = [];
    let runBucket: Bucket | null = null;
    const flush = () => {
      if (run.length === 1) items.push({ type: 'call', call: run[0]! });
      else if (run.length > 1)
        items.push({ type: 'group', id: `g-${run[0]!.id}`, bucket: runBucket!, calls: run });
      run = [];
      runBucket = null;
    };
    list.forEach((e, idx) => {
      if (e.type === 'thinking') {
        // 只有空白的思考（中转站常发 "\n" / " " 这样的 reasoning 分片）不画成空的「已思考」块
        if (!e.text.trim()) return;
        flush();
        const next = list[idx + 1];
        const nextAt = next ? (next.type === 'tool' ? next.call.startedAt : next.at) : undefined;
        const running = isLive && idx === list.length - 1;
        const explicitEnd =
          e.explicitEnd !== undefined && e.at !== undefined && e.explicitEnd > e.at
            ? e.explicitEnd
            : undefined;
        items.push({
          type: 'thinking',
          id: e.id,
          text: e.text,
          running,
          startedAt: e.at,
          endedAt: running
            ? undefined
            : (explicitEnd ?? nextAt ?? (next ? e.lastAt : (endAt ?? e.lastAt))),
        });
        return;
      }
      if (e.type === 'interject') {
        flush();
        items.push({ type: 'interject', id: e.id, text: e.text, at: e.at });
        return;
      }
      if (e.type === 'plan') {
        flush();
        items.push({
          type: 'plan',
          id: e.id,
          ...(e.planId ? { planId: e.planId } : {}),
          entries: e.entries,
          ...(e.markdown ? { markdown: e.markdown } : {}),
          ...(e.uri ? { uri: e.uri } : {}),
          ...(e.at !== undefined ? { at: e.at } : {}),
        });
        return;
      }
      if (isFocusToolName(e.call.name)) {
        const focus = extractFocusTextFromCall(e.call);
        if (focus) {
          flush();
          const prev = items[items.length - 1];
          if (!(prev?.type === 'focus' && prev.text === focus)) {
            items.push({
              type: 'focus',
              id: e.call.id,
              text: focus,
              ...(e.call.startedAt !== undefined ? { at: e.call.startedAt } : {}),
            });
          }
        }
        return;
      }
      const kind = classifyTool(e.call.name);
      if (kind === 'subagent') {
        flush();
        items.push({
          type: 'subagent',
          call: e.call,
          children: build(childrenOf.get(e.call.id) ?? [], isLive && e.call.status === 'running'),
        });
        return;
      }
      if (!groupTools) {
        flush();
        items.push({ type: 'call', call: e.call });
        return;
      }
      const b = bucketOf(kind);
      if (runBucket !== null && runBucket !== b) flush();
      runBucket = b;
      run.push(e.call);
    });
    flush();
    return items;
  };
  return build(top, live);
}

// ───────────────────────── 分组摘要 ─────────────────────────

export interface GroupStats {
  files: number;
  searches: number;
  lists: number;
  webs: number;
  commands: number;
  edits: number;
  others: number;
  failed: number;
  running: number;
  added: number;
  removed: number;
}

export function groupStats(calls: readonly ToolCall[]): GroupStats {
  const s: GroupStats = {
    files: 0,
    searches: 0,
    lists: 0,
    webs: 0,
    commands: 0,
    edits: 0,
    others: 0,
    failed: 0,
    running: 0,
    added: 0,
    removed: 0,
  };
  const editedFiles = new Set<string>();
  for (const c of calls) {
    if (c.status === 'error') s.failed++;
    if (c.status === 'running') s.running++;
    switch (classifyTool(c.name)) {
      case 'read':
        s.files++;
        break;
      case 'search':
        s.searches++;
        break;
      case 'list':
        s.lists++;
        break;
      case 'web':
        s.webs++;
        break;
      case 'command':
        s.commands++;
        break;
      case 'edit':
      case 'write': {
        const d = diffsOf(c);
        if (d.length) {
          for (const f of d) editedFiles.add(f.file || c.id);
          s.added += d.reduce((n, x) => n + x.diff.added, 0);
          s.removed += d.reduce((n, x) => n + x.diff.removed, 0);
        } else editedFiles.add(c.id);
        break;
      }
      default:
        s.others++;
    }
  }
  s.edits = editedFiles.size;
  return s;
}

/** 分组标题：「已探索 3 个文件、5 次搜索」「正在运行 2 条命令」「已编辑 3 个文件」「调用了 4 个工具」 */
export function groupTitle(bucket: Bucket, calls: readonly ToolCall[]): string {
  const s = groupStats(calls);
  const running = s.running > 0;
  if (bucket === 'explore') {
    const parts: string[] = [];
    if (s.files) parts.push(t('ui.usage-tools.files', s.files));
    if (s.searches) parts.push(t('ui.usage-tools.searches', s.searches));
    if (s.lists) parts.push(t('ui.usage-tools.folders', s.lists));
    if (s.webs) parts.push(t('ui.usage-tools.web-lookups', s.webs));
    const body = parts.join(t('、'));
    return running ? t('ui.usage-tools.exploring', body) : t('ui.usage-tools.explored', body);
  }
  if (bucket === 'command')
    return running
      ? t('ui.usage-tools.running-commands', s.commands)
      : t('ui.usage-tools.ran-commands', s.commands);
  if (bucket === 'edit')
    return running
      ? t('ui.usage-tools.editing-files', s.edits)
      : t('ui.usage-tools.edited-files', s.edits);
  return running
    ? t('ui.usage-tools.calling-tools', calls.length)
    : t('ui.usage-tools.called-tools', calls.length);
}

// ───────────────────────── 耗时 ─────────────────────────

export function callDuration(c: Pick<ToolCall, 'startedAt' | 'endedAt'>): number | undefined {
  if (c.startedAt === undefined || c.endedAt === undefined) return undefined;
  const d = c.endedAt - c.startedAt;
  return d > 0 ? d : undefined;
}

export function groupDuration(calls: readonly ToolCall[]): number | undefined {
  const starts = calls.map((c) => c.startedAt).filter((x): x is number => x !== undefined);
  const ends = calls.map((c) => c.endedAt).filter((x): x is number => x !== undefined);
  if (!starts.length || !ends.length || calls.some((c) => c.status === 'running')) return undefined;
  return Math.max(0, Math.max(...ends) - Math.min(...starts));
}

export function formatDuration(ms: number | undefined): string {
  if (ms === undefined) return '';
  if (ms < 1000) return `${Math.round(ms)}ms`;
  if (ms < 60_000) return `${(ms / 1000).toFixed(ms < 10_000 ? 1 : 0)}s`;
  const m = Math.floor(ms / 60_000);
  const s = Math.round((ms % 60_000) / 1000);
  return `${m}m ${String(s).padStart(2, '0')}s`;
}

/** 整个时间线里是否还有运行中的调用 */
export function hasRunning(items: readonly TimelineItem[]): boolean {
  return items.some((it) => {
    if (it.type === 'call') return it.call.status === 'running';
    if (it.type === 'group') return it.calls.some((c) => c.status === 'running');
    if (it.type === 'subagent') return it.call.status === 'running' || hasRunning(it.children);
    if (it.type === 'interject' || it.type === 'plan' || it.type === 'focus') return false;
    return it.running;
  });
}
