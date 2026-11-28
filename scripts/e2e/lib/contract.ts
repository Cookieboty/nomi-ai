// 从测试进程直连内核的契约 WebSocket（与视图同一条路：页面地址片段里的回环地址与一次性 token）。
// 用来断言没有界面入口的过程（如 harness.listAcpSessions），以及核对界面背后的后端状态。
import { createClient, createWebSocketClientTransport } from '@nomi-ai/contract';
import { appContract, resolveHostTransport } from '@nomi-ai/contract/app';

export function connectContract(chatPageUrl: string) {
  const url = new URL(chatPageUrl);
  const config = resolveHostTransport(url.hash);
  if (!config) throw new Error(`no host transport in ${chatPageUrl}`);
  // 内核只接受视图来源的 WebSocket：带上视图页的 Origin
  const transport = createWebSocketClientTransport({
    ...config,
    surface: 'chat',
    reconnect: false,
    createSocket: (u: string, protocols: string[]) =>
      new WebSocket(u, { protocols, headers: { Origin: url.origin } } as never) as never,
  });
  const client = createClient(appContract, transport);
  return { client, close: () => transport.close() };
}
