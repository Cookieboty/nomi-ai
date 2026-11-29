/**
 * 工具轨迹事件归并（事件流 → TraceEntry[]）、增量缓存与悬空调用收尾。
 */
import type { HarnessTraceEvent } from '../../services/harnessClient';

import type { ToolCall, TraceEntry } from './types';

// ───────────────────────── 事件 → 调用 ─────────────────────────

/** reduceTrace 的中间状态：可以接着往后折叠新事件（见 reduceTraceCached） */
interface ReduceState {
  entries: TraceEntry[];
  byKey: Map<string, ToolCall>;
  planByKey: Map<string, number>;
  running: ToolCall[];
  /** 每个调用所在的条目下标（增量折叠时换掉被改的调用） */
  entryOf: Map<ToolCall, number>;
  seq: number;
}

function emptyReduceState(): ReduceState {
  return {
    entries: [],
    byKey: new Map(),
    planByKey: new Map(),
    running: [],
    entryOf: new Map(),
    seq: 0,
  };
}

/**
 * 把 events[from..] 折叠进 st。owned = 这次折叠里新建 / 已复制过的对象：之前结果里的条目与调用
 * 是共享出去的（调用方可能按引用做缓存），改动前先复制一份再改；owned 为 null 时全部可以就地改。
 */
function foldTrace(
  st: ReduceState,
  events: readonly HarnessTraceEvent[],
  from: number,
  owned: Set<object> | null,
): void {
  const { entries, byKey, running, entryOf } = st;
  const own = <T extends object>(o: T): T => {
    owned?.add(o);
    return o;
  };
  /** 拿到可以改的调用：不是这次折叠建的就复制，并替换条目 / 索引里的引用 */
  const writable = (c: ToolCall): ToolCall => {
    if (!owned || owned.has(c)) return c;
    const copy = own({ ...c });
    const at = entryOf.get(c);
    entryOf.delete(c);
    if (at !== undefined) {
      entries[at] = own({ ...(entries[at] as Extract<TraceEntry, { type: 'tool' }>), call: copy });
      entryOf.set(copy, at);
    }
    for (const [k, v] of byKey) if (v === c) byKey.set(k, copy);
    const ri = running.indexOf(c);
    if (ri >= 0) running[ri] = copy;
    return copy;
  };
  const pushTool = (call: ToolCall, textAt: number | undefined) => {
    entryOf.set(call, entries.length);
    entries.push(own({ type: 'tool', call, ...(textAt !== undefined ? { textAt } : {}) }));
  };

  const finish = (c0: ToolCall, ev: Extract<HarnessTraceEvent, { type: 'tool' }>) => {
    const c = writable(c0);
    c.status = ev.status === 'error' ? 'error' : 'done';
    c.endedAt = ev.endedAt ?? ev.at ?? c.endedAt;
    if (ev.title !== undefined && c.title === undefined) c.title = ev.title;
    if (ev.output !== undefined) c.output = ev.output;
    if (ev.input !== undefined && c.input === undefined) c.input = ev.input;
    if (c.name === 'tool' && ev.name !== 'tool') c.name = ev.name;
    const i = running.indexOf(c);
    if (i >= 0) running.splice(i, 1);
  };

  for (let n = from; n < events.length; n++) {
    const ev = events[n]!;
    // 子代理的正文、思考和用户直接对它说的话只在子任务侧栏里显示（SubagentPane/project.ts）
    if (ev.type === 'agent-text' || ev.type === 'agent-input') continue;
    if (ev.type === 'thinking' && ev.parentId) continue;
    if (ev.type === 'thinking') {
      const last = entries[entries.length - 1];
      if (last?.type === 'thinking' && last.textAt === ev.textAt) {
        const th = owned && !owned.has(last) ? own({ ...last }) : last;
        entries[entries.length - 1] = th;
        th.text += ev.text;
        const end = ev.endedAt ?? ev.at;
        if (end !== undefined) th.lastAt = end;
        if (ev.endedAt !== undefined) th.explicitEnd = ev.endedAt;
      } else
        entries.push(
          own({
            type: 'thinking',
            id: `th-${st.seq++}`,
            text: ev.text,
            at: ev.at,
            lastAt: ev.endedAt ?? ev.at,
            ...(ev.endedAt !== undefined ? { explicitEnd: ev.endedAt } : {}),
            ...(ev.textAt !== undefined ? { textAt: ev.textAt } : {}),
          }),
        );
      continue;
    }
    if (ev.type === 'interject') {
      entries.push(
        own({
          type: 'interject',
          id: `ij-${st.seq++}`,
          text: ev.text,
          at: ev.at,
          ...(ev.textAt !== undefined ? { textAt: ev.textAt } : {}),
        }),
      );
      continue;
    }
    if (ev.type === 'plan') {
      const key = ev.planId || 'default';
      const existingIdx = st.planByKey.get(key);
      const prev = existingIdx !== undefined ? entries[existingIdx] : undefined;
      if (existingIdx !== undefined && prev?.type === 'plan') {
        entries[existingIdx] = own({
          type: 'plan',
          id: prev.id,
          ...(ev.planId ? { planId: ev.planId } : {}),
          entries: ev.entries,
          ...(ev.markdown ? { markdown: ev.markdown } : {}),
          ...(ev.uri ? { uri: ev.uri } : {}),
          ...(ev.at !== undefined ? { at: ev.at } : prev.at !== undefined ? { at: prev.at } : {}),
          ...(prev.textAt !== undefined ? { textAt: prev.textAt } : {}),
        });
      } else {
        const idx = entries.length;
        entries.push(
          own({
            type: 'plan',
            id: `pl-${st.seq++}`,
            ...(ev.planId ? { planId: ev.planId } : {}),
            entries: ev.entries,
            ...(ev.markdown ? { markdown: ev.markdown } : {}),
            ...(ev.uri ? { uri: ev.uri } : {}),
            ...(ev.at !== undefined ? { at: ev.at } : {}),
            ...(ev.textAt !== undefined ? { textAt: ev.textAt } : {}),
          }),
        );
        st.planByKey.set(key, idx);
      }
      continue;
    }
    const key = ev.id ?? ev.detail;
    if (ev.status === 'start') {
      const existing = key ? byKey.get(key) : undefined;
      if (existing) {
        // 重复的 start（如 Grok / ACP 的 tool_call 更新）：补全参数、实时输出与工具名
        const w = writable(existing);
        if (ev.title !== undefined) w.title = ev.title;
        if (ev.input !== undefined) w.input = ev.input;
        if (ev.output !== undefined) w.output = ev.output;
        if (w.name === 'tool' && ev.name !== 'tool') w.name = ev.name;
        continue;
      }
      const call: ToolCall = own({
        id: key ?? `call-${st.seq++}`,
        name: ev.name,
        status: 'running',
        ...(ev.title !== undefined ? { title: ev.title } : {}),
        input: ev.input,
        output: ev.output,
        startedAt: ev.at,
        parentId: ev.parentId,
      });
      if (key) byKey.set(key, call);
      running.push(call);
      pushTool(call, ev.textAt);
      continue;
    }
    // done / error
    let target = key ? byKey.get(key) : undefined;
    if (!target) {
      for (let i = running.length - 1; i >= 0; i--) {
        const r = running[i]!;
        if (ev.name === 'tool' || r.name === ev.name) {
          target = r;
          break;
        }
      }
    }
    if (target) finish(target, ev);
    else {
      // 没见过开始事件：直接作为一条已结束的调用
      const call: ToolCall = own({
        id: key ?? `call-${st.seq++}`,
        name: ev.name,
        status: ev.status === 'error' ? 'error' : 'done',
        ...(ev.title !== undefined ? { title: ev.title } : {}),
        input: ev.input,
        output: ev.output,
        startedAt: ev.at,
        endedAt: ev.endedAt ?? ev.at,
        parentId: ev.parentId,
      });
      if (key) byKey.set(key, call);
      pushTool(call, ev.textAt);
    }
  }
}

/** 把一串 tool / thinking 事件归并为条目（开始与结果按调用 id 配对，缺 id 时按同名最近一个运行中的） */
export function reduceTrace(events: readonly HarnessTraceEvent[]): TraceEntry[] {
  const st = emptyReduceState();
  foldTrace(st, events, 0, null);
  return st.entries;
}

/** Nomi 生图工具的结果里带的素材库地址 */
const GENERATED_IMAGE_URL = /chat-asset:\/\/images\/[A-Za-z0-9._-]+/;

/**
 * 一轮回复里生成的图片（image_generate 成功的结果）：发历史给模型时附上地址，
 * 下一轮「把它改一下」时模型才知道改哪张（回复正文里按工具说明不贴图片链接）
 */
export function generatedImagesInTrace(events: readonly HarnessTraceEvent[] | undefined): string[] {
  const out: string[] = [];
  for (const ev of events ?? []) {
    if (ev.type !== 'tool' || ev.name !== 'image_generate' || ev.status !== 'done') continue;
    const url = GENERATED_IMAGE_URL.exec(ev.output ?? '')?.[0];
    if (url && !out.includes(url)) out.push(url);
  }
  return out;
}

/**
 * 还没收尾的工具调用（有开始、没有结束）补一条「已停止」：一轮被停止 / 出错时调用结果永远不会回来，
 * 不补的话时间线一直显示运行中（看上去像工具没停）。只看带 id 的调用；返回要追加的事件（没有就空数组）。
 */
export function closeOpenCalls(
  events: readonly HarnessTraceEvent[],
  at: number,
  output: string,
): HarnessTraceEvent[] {
  const open = new Map<string, Extract<HarnessTraceEvent, { type: 'tool' }>>();
  for (const ev of events) {
    if (ev.type !== 'tool') continue;
    const key = ev.id ?? ev.detail;
    if (!key) continue;
    if (ev.status === 'start') {
      if (!open.has(key)) open.set(key, ev);
    } else open.delete(key);
  }
  return [...open.entries()].map(([key, ev]) => ({
    type: 'tool' as const,
    name: ev.name,
    status: 'error' as const,
    ...(ev.id ? { id: ev.id } : { detail: key }),
    output,
    at,
    ...(ev.parentId ? { parentId: ev.parentId } : {}),
  }));
}

/**
 * 已结束的一轮（不再流式）：悬空的调用按已停止显示。旧消息里存下的轨迹可能没有收尾，同一个数组只算一次。
 */
const settledCache = new WeakMap<readonly HarnessTraceEvent[], readonly HarnessTraceEvent[]>();
export function settleTrace(
  events: readonly HarnessTraceEvent[],
  output: string,
): readonly HarnessTraceEvent[] {
  const hit = settledCache.get(events);
  if (hit) return hit;
  const last = events.reduce((m, e) => Math.max(m, e.at ?? 0), 0);
  const extra = closeOpenCalls(events, last, output);
  const out = extra.length ? [...events, ...extra] : events;
  settledCache.set(events, out);
  return out;
}

/**
 * reduceTrace 的缓存版：同一个轨迹数组只归并一次（会话视图的状态行和助手正文共用结果）。
 * 流式时轨迹只在有新事件时换新数组（AiChatContext 的 traceSnap、liveState 的 concat），
 * 但仍按（数组, 长度）做键，防止有人就地追加后拿到旧结果。
 * 新数组是上一份的延长（前缀里的事件是同一批对象）时只折叠新到的事件，结果与整段重算一致；
 * 没改到的条目 / 调用沿用上一份结果里的对象，改到的换成新对象（旧结果不被改动）。
 * 返回值是共享的：调用方不得修改。
 */
const reducedCache = new WeakMap<
  readonly HarnessTraceEvent[],
  { len: number; entries: TraceEntry[] }
>();
/** 每条轨迹（按第一个事件认）最近一次归并的状态：下一帧的数组若是它的延长就接着折叠 */
interface Resumable {
  events: readonly HarnessTraceEvent[];
  len: number;
  st: ReduceState;
}
const resumeCache = new WeakMap<HarnessTraceEvent, Resumable>();

function extendsPrefix(prev: Resumable, events: readonly HarnessTraceEvent[]): boolean {
  if (events.length < prev.len) return false;
  const old = prev.events;
  if (old.length < prev.len) return false;
  for (let i = prev.len - 1; i >= 0; i--) if (old[i] !== events[i]) return false;
  return true;
}

export function reduceTraceCached(events: readonly HarnessTraceEvent[]): TraceEntry[] {
  const hit = reducedCache.get(events);
  if (hit && hit.len === events.length) return hit.entries;
  const first = events[0];
  const prev = first ? resumeCache.get(first) : undefined;
  let st: ReduceState;
  if (prev && prev.len > 0 && extendsPrefix(prev, events)) {
    // 接着上一份折叠：内部索引直接接手（上一份状态作废），条目数组与 planByKey 浅拷一份
    st = { ...prev.st, entries: prev.st.entries.slice(), planByKey: new Map(prev.st.planByKey) };
    foldTrace(st, events, prev.len, new Set());
  } else {
    st = emptyReduceState();
    foldTrace(st, events, 0, null);
  }
  if (first) resumeCache.set(first, { events, len: events.length, st });
  reducedCache.set(events, { len: events.length, entries: st.entries });
  return st.entries;
}

/** 旧消息只存了 `["Read ✓", "Bash ✗", "Grep"]` 这样的字符串：还原成已结束的调用 */
export function entriesFromLegacyTools(tools: readonly string[]): TraceEntry[] {
  return tools.map((label, i) => {
    const m = /^(.*?)\s*([✓✗])?$/u.exec(label.trim());
    const name = m?.[1] || label;
    const mark = m?.[2];
    return {
      type: 'tool' as const,
      call: {
        id: `legacy-${i}`,
        name,
        status: mark === '✗' ? ('error' as const) : ('done' as const),
      },
    };
  });
}
