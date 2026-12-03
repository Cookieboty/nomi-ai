/**
 * CLI 模式 agent 竖排 rail 的取数（纯函数，界面与测试共用）。
 *
 * CLI 模式的会话列表与项目树始终挂在「某一个 agent」上（默认 Nomi），没有「全部」视图；
 * 竖排这一列就是这唯一一份视图的切换器：
 *   · Nomi 常驻第一枚（它的会话同样能单独看）；
 *   · 后面排**已安装**的 CLI，装了几个就排几个，不截断（竖排够长，多出来的往下顺延）；
 *   · 没自定义过 → 已装 CLI 里「有会话的优先、其次会话多的、再其次默认顺序」；
 *   · 自定义过 → 按用户排的顺序（没排到的 agent 不进条）。
 */
import { isNomiDelegated, MAIN_TAB_ID, type HarnessTabMeta } from '../../services/harnessClient';
import type { ConversationBackend } from '../../types/chat';

/** 常驻第一枚：Nomi（收不起来，永远在条上） */
export const PINNED_AGENT: ConversationBackend = 'nomi';

/** 一枚是不是常驻的（不能收起、不能左右挪） */
export const isPinnedAgent = (b: ConversationBackend): boolean => b === PINNED_AGENT;

/** 候选里的 CLI（去掉常驻的 Nomi） */
const clisOf = (all: readonly ConversationBackend[]): ConversationBackend[] =>
  all.filter((b) => b !== PINNED_AGENT);

/** 拼回「Nomi 在前 + 后面的 CLI」（不截断：装了几个就排几个） */
const withPinned = (
  all: readonly ConversationBackend[],
  clis: readonly ConversationBackend[],
): ConversationBackend[] => (all.includes(PINNED_AGENT) ? [PINNED_AGENT, ...clis] : [...clis]);

/** 自动顺序：Nomi 打头，CLI 里有会话的在前、会话多的在前，其余按默认顺序 */
export function autoAgentStrip(
  all: readonly ConversationBackend[],
  counts: Partial<Record<ConversationBackend, number>>,
): ConversationBackend[] {
  const clis = clisOf(all).sort((a, b) => (counts[b] ?? 0) - (counts[a] ?? 0));
  return withPinned(all, clis);
}

/**
 * 最终显示：自定义优先（仍存在、去重），没自定义时用自动顺序。
 * pin = 当前视图的 agent：一定留在条上（视图挂在一个看不见的图标上没法切走）。
 */
export function resolveAgentStrip(
  all: readonly ConversationBackend[],
  order: readonly ConversationBackend[] | null,
  counts: Partial<Record<ConversationBackend, number>>,
  pin?: ConversationBackend | null,
): ConversationBackend[] {
  const auto = autoAgentStrip(all, counts);
  let list = auto;
  if (order?.length) {
    const kept = order.filter(
      (b, i) => b !== PINNED_AGENT && all.includes(b) && order.indexOf(b) === i,
    );
    // 写到过 Nomi（新版写回的都带它）：自定义列表就是最终结果，哪怕 CLI 全收起来了；
    // 只有旧版本存的纯 CLI 列表全部失效时才回落到自动顺序。
    list = kept.length || order.includes(PINNED_AGENT) ? withPinned(all, kept) : auto;
  }
  if (!pin || !all.includes(pin) || list.includes(pin)) return list;
  // 正在看的那枚一定留在条上：补到末尾（Nomi 始终在第一枚）
  return withPinned(all, [...clisOf(list), pin]);
}

/** 设置菜单里一行：图标条里的按条内顺序在前，其余按默认顺序接在后面 */
export function agentMenuOrder(
  all: readonly ConversationBackend[],
  visible: readonly ConversationBackend[],
): ConversationBackend[] {
  const head = visible.filter((b) => all.includes(b));
  return [...head, ...all.filter((b) => !head.includes(b))];
}

/** 加 / 减 一枚（加回时排到末尾，不挤掉任何已显示的；Nomi 收不起来）；返回写回偏好的新列表 */
export function toggleAgentInStrip(
  all: readonly ConversationBackend[],
  visible: readonly ConversationBackend[],
  backend: ConversationBackend,
  show: boolean,
): ConversationBackend[] {
  if (isPinnedAgent(backend)) return [...visible];
  if (!show) return visible.filter((b) => b !== backend);
  if (visible.includes(backend)) return [...visible];
  return withPinned(all, [...clisOf(visible), backend]);
}

/** 左移（delta = -1）/ 右移（delta = 1）一位（常驻的 Nomi 不挪，也不能把 CLI 挪到 Nomi 前面） */
export function moveAgentInStrip(
  visible: readonly ConversationBackend[],
  backend: ConversationBackend,
  delta: number,
): ConversationBackend[] {
  if (isPinnedAgent(backend)) return [...visible];
  const i = visible.indexOf(backend);
  const to = i + delta;
  if (i < 0 || to < 0 || to >= visible.length || isPinnedAgent(visible[to]!)) return [...visible];
  const next = [...visible];
  const [x] = next.splice(i, 1);
  next.splice(to, 0, x!);
  return next;
}

/** 自定义顺序补上没提过的（写回时用）：界面顺序就是最终顺序，不需要再补 */
export const keepOnlyKnown = (
  all: readonly ConversationBackend[],
  list: readonly ConversationBackend[],
): ConversationBackend[] => list.filter((b) => all.includes(b));

/** 图标下小提示灯的状态（沿用会话行那套；'' = 不亮） */
export type AgentLive =
  '' | 'running' | 'queued' | 'error' | 'done' | 'unread' | 'background' | 'dormant';

/** 单个会话标签的状态（与 SidebarRows 的 liveOf 同一口径） */
const tabLive = (t: HarnessTabMeta): AgentLive => {
  if (t.status === 'running' || t.status === 'queued' || t.status === 'error') return t.status;
  if (t.finished) return 'done';
  if (t.unread > 0) return 'unread';
  if (t.background) return 'background';
  return t.dormant ? 'dormant' : '';
};

const latest = (list: readonly HarnessTabMeta[]): HarnessTabMeta | undefined =>
  list.reduce<HarnessTabMeta | undefined>(
    (a, b) => (!a || b.updatedAt >= a.updatedAt ? b : a),
    undefined,
  );

/**
 * 某个 agent 现在的活动状态：
 *   · 名下还有会话在跑（running / queued）→ 亮运行灯；几个同时在跑时以**最后有更新的那个**为准；
 *   · 都跑完了 → 取最近一个会话的结束状态（完成 / 失败 / 未读…，与行内提示灯一致）。
 */
export function agentLive(
  backend: ConversationBackend,
  tabs: readonly HarnessTabMeta[],
  opts?: {
    /** Nomi 没有标签：正在回复的会话 id */
    running?: ReadonlySet<string>;
    /** 最近一轮结束状态（按会话 id） */
    outcomes?: Readonly<Record<string, string>>;
    /** Nomi 的会话，用来找「最后一个」 */
    convs?: readonly { id: string; backend?: ConversationBackend; updatedAt: number }[];
  },
): AgentLive {
  if (backend === PINNED_AGENT) {
    if (opts?.running?.size) return 'running';
    const nomiConvs = opts?.convs?.filter((c) => !c.backend || c.backend === PINNED_AGENT);
    const last = nomiConvs?.reduce(
      (a, b) => (!a || b.updatedAt >= a.updatedAt ? b : a),
      undefined as { id: string; backend?: ConversationBackend; updatedAt: number } | undefined,
    );
    if (!last) return '';
    const outcome = opts?.outcomes?.[last.id];
    if (outcome === 'done' || outcome === 'error') return outcome;
    return '';
  }
  const mine = tabs.filter(
    (t) => t.backend === backend && t.id !== MAIN_TAB_ID && !isNomiDelegated(t),
  );
  if (!mine.length) return '';
  const busy = mine.filter((t) => t.status === 'running' || t.status === 'queued');
  if (busy.length) return busy.length > 1 ? tabLive(latest(busy)!) : tabLive(busy[0]!);
  return tabLive(latest(mine)!);
}
