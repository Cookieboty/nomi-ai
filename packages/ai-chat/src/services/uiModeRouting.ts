/**
 * Agents 模式 / CLI 模式之间的会话归属（docs/development/coding-agents.md）：
 * - Nomi 派出的 agent（带委派标记）属于 Nomi：只在来源对话旁的标签区、任务页、看板里看，
 *   不在独立 CLI 界面里打开；
 * - 独立 CLI 会话（用户自己在 CLI 模式里开的）属于 CLI 模式：打开它之前先切到 CLI 模式。
 */
import { getCliPresent, getUiMode, setUiMode } from './chatPrefs';
import { MAIN_TAB_ID, isNomiDelegated, type HarnessTabMeta } from './harnessClient';

/** 用户自己开的 CLI 会话（不是 Nomi 主对话的主槽，也不是 Nomi 派出的 agent） */
export function isStandaloneCliTab(
  tab: Pick<HarnessTabMeta, 'id' | 'backend' | 'delegation'>,
): boolean {
  return tab.id !== MAIN_TAB_ID && tab.backend !== 'nomi' && !isNomiDelegated(tab);
}

/** 这次进 CLI 模式是为了打开指定会话：切模式时不要再恢复离开前的会话（见 useModeRedirect） */
let explicitEntry = false;

/** 要打开一个独立 CLI 会话：先进 CLI 模式（Agents 模式下 CLI 会话会被带回 Nomi） */
export function enterCliModeFor(backend: string | undefined): void {
  if (!backend || backend === 'nomi' || !getCliPresent()) return;
  if (getUiMode() === 'cli') return;
  explicitEntry = true;
  setUiMode('cli');
}

/** 读一次并清掉「为打开指定会话而进 CLI 模式」的标记 */
export function consumeExplicitCliEntry(): boolean {
  const v = explicitEntry;
  explicitEntry = false;
  return v;
}

/** 右上角按钮的后台提醒：独立 CLI 会话有几个、几个在跑 / 排队、有没有等授权的 */
export function standaloneActivity(
  tabs:
    | readonly Pick<HarnessTabMeta, 'id' | 'backend' | 'delegation' | 'status' | 'sandboxPending'>[]
    | undefined,
): { standalone: number; busy: number; attention: boolean } {
  let standalone = 0;
  let busy = 0;
  let attention = false;
  for (const tab of tabs ?? []) {
    if (!isStandaloneCliTab(tab)) continue;
    standalone++;
    if (tab.status === 'running' || tab.status === 'queued') busy++;
    if (tab.sandboxPending?.length) attention = true;
  }
  return { standalone, busy, attention };
}
