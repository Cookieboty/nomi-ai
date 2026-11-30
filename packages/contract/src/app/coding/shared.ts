import { z } from 'zod';

export const byId = z.object({ id: z.string() });
export const cwd = z.object({ cwd: z.string() });
export const cwdPaths = z.object({ cwd: z.string(), paths: z.array(z.string()) });
export const cwdFile = z.object({ cwd: z.string(), path: z.string() });
export const carry = { carry: z.boolean().optional() };
/** 内置 CLI id（未知值由主进程按原规则处理：更新退回 claude，账号报错） */
export const cliKind = z.string();

export const CliLauncherSettings = z.object({
  enabled: z.boolean(),
  command: z.string().max(8192),
  accountSource: z.enum(['local', 'nomi']).optional(),
  hasLocalLogin: z.boolean().optional(),
});
