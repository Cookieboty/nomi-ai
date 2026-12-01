/** 命令执行时按需读取的本机数据（只读主进程缓存 / 账本，不联网、不碰凭据） */
import { cliAccountClient } from '../services/cliAccountClient';
import { cliLauncherClient } from '../services/cliLauncherClient';
import { cliUpdateClient } from '../services/cliUpdateClient';
import { gatewayClient, gatewayClientAvailable } from '../services/gatewayClient';
import { harnessClient } from '../services/harnessClient';
import { providerClient } from '../services/providerClient';
import { usageClient, type UsageEndpointInfo } from '../services/usageClient';
import type { ConversationBackend } from '../types/chat';
import { hasOfficialAccount } from '../utils/cliCaps';

import type { SlashData } from './types';

const soft = async <T>(p: () => Promise<T>): Promise<T | null> => {
  try {
    return await p();
  } catch {
    return null;
  }
};

const isEndpoint = (u: unknown): u is UsageEndpointInfo => {
  const x = u as Partial<UsageEndpointInfo> | null;
  return !!x && typeof x === 'object' && !!x.today && !!x.week && Array.isArray(x.byModel);
};

export async function loadSlashData(
  backend: ConversationBackend,
  tabId?: string | null,
  nomiLongContext?: boolean,
  nomiContextTokens?: number,
): Promise<SlashData> {
  const cli = backend !== 'nomi';
  if (cli) await cliLauncherClient.get().catch(() => undefined);
  const accountKind = cli && hasOfficialAccount(backend) ? backend : null;
  const [clis, usage, quotas, accounts, tabs, nomiProviders, gateway, nomiCtx] = await Promise.all([
    cli && cliUpdateClient.available()
      ? soft(() => cliUpdateClient.inspect(false))
      : Promise.resolve(null),
    usageClient.available() ? soft(() => usageClient.endpoint(backend)) : Promise.resolve(null),
    cli && usageClient.available() ? soft(() => usageClient.quota()) : Promise.resolve(null),
    accountKind ? soft(() => cliAccountClient.list(accountKind)) : Promise.resolve(null),
    cli && tabId && harnessClient.available()
      ? soft(() => harnessClient.tabs())
      : Promise.resolve(null),
    !cli ? soft(() => providerClient.state()) : Promise.resolve(null),
    gatewayClientAvailable() ? soft(() => gatewayClient.state()) : Promise.resolve(null),
    !cli && gatewayClientAvailable()
      ? soft(() => gatewayClient.nomiContext('chat', nomiLongContext, nomiContextTokens))
      : Promise.resolve(null),
  ]);
  const cliTab =
    tabs && Array.isArray(tabs.tabs) ? (tabs.tabs.find((x) => x.id === tabId) ?? null) : null;
  const cliAccount = Array.isArray(accounts)
    ? ((cliTab?.accountId
        ? accounts.find((a) => a.kind === accountKind && a.id === cliTab.accountId)
        : undefined) ??
      accounts.find((a) => a.kind === accountKind && a.active) ??
      null)
    : null;
  return {
    cli: Array.isArray(clis) ? (clis.find((c) => c.kind === backend) ?? null) : null,
    usage: isEndpoint(usage) ? usage : null,
    quota: Array.isArray(quotas) ? (quotas.find((q) => q.id === backend) ?? null) : null,
    cliAccount,
    cliTab,
    nomiProviders: nomiProviders && Array.isArray(nomiProviders.providers) ? nomiProviders : null,
    nomiGateway: gateway && Array.isArray(gateway.providers) ? gateway : null,
    nomiWindow: nomiCtx && nomiCtx.window > 0 ? nomiCtx.window : null,
  };
}
