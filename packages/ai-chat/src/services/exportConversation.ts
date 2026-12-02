/**
 * 导出单个会话为 Markdown 或 JSON：
 * 支持 Nomi 普通对话、托管主对话与 CLI 标签会话；桌面端走契约原生保存框，浏览器预览回退为 Blob 下载。
 */
import { t } from '@nomi-ai/ui';

import type { ChatMessage, ConversationBackend } from '../types/chat';
import { ENDPOINT_FULL } from '../utils/endpointBadge';

import { api, hasTransport } from './api';
import type { ConversationStore } from './conversationStore';
import { harnessClient, type HarnessTraceEvent, type HarnessUsage } from './harnessClient';

export type ExportFormat = 'md' | 'json';

export interface ExportOptions {
  format: ExportFormat;
  includeTrace?: boolean;
  includeMeta?: boolean;
}

export interface ExportConversationResult {
  ok: boolean;
  path?: string;
  fileName: string;
}

export interface ExportImageRef {
  name?: string;
  source?: string;
  path?: string;
  url?: string;
}

export interface ExportSourceRef {
  n: number;
  title: string;
  path: string;
  page?: number;
}

export interface ExportMessage {
  id: string;
  role: 'user' | 'assistant';
  content: string;
  timestamp: number;
  model?: string;
  responseModel?: string;
  runtimeBackend?: string;
  error?: string;
  stopped?: boolean;
  origin?: 'background' | 'compaction';
  durationMs?: number;
  usage?: HarnessUsage;
  trace?: HarnessTraceEvent[];
  images?: ExportImageRef[];
  sources?: ExportSourceRef[];
}

export interface ExportSource {
  id: string;
  title: string;
  backend: ConversationBackend;
  runtimeBackend?: string;
  createdAt: number;
  updatedAt: number;
  messages: ExportMessage[];
}

function backendLabel(backend: string): string {
  return (ENDPOINT_FULL as Record<string, (() => string) | undefined>)[backend]?.() ?? backend;
}

function localDateStamp(now: number): string {
  const d = new Date(now);
  const y = d.getFullYear();
  const m = String(d.getMonth() + 1).padStart(2, '0');
  const day = String(d.getDate()).padStart(2, '0');
  return `${y}-${m}-${day}`;
}

function replaceUnsafeFileChars(input: string): string {
  let out = '';
  for (const ch of input) {
    const code = ch.charCodeAt(0);
    if (code < 0x20 || code === 0x7f || '/\\:*?"<>|'.includes(ch)) out += '-';
    else out += ch;
  }
  return out;
}

/** 构造安全的默认导出文件名（不含目录、非法字符与超长片段） */
export function buildExportFileName(title: string, format: ExportFormat, now = Date.now()): string {
  let stem = replaceUnsafeFileChars(title)
    .replace(/-+/g, '-')
    .trim()
    .replace(/^[.-]+|[.-]+$/g, '')
    .trim();
  if (stem.length > 60) stem = stem.slice(0, 60).trim();
  if (!stem) stem = 'nomi-chat';
  return `${stem}-${localDateStamp(now)}.${format}`;
}

function sanitizeChatMessage(m: ChatMessage): ExportMessage {
  return {
    id: m.id,
    role: m.role === 'assistant' ? 'assistant' : 'user',
    content: m.content ?? '',
    timestamp: m.timestamp,
    ...(m.modelId ? { model: m.modelId } : {}),
    ...(m.responseModel ? { responseModel: m.responseModel } : {}),
    ...(m.runtimeBackend ? { runtimeBackend: m.runtimeBackend } : {}),
    ...(m.error ? { error: m.error } : {}),
    ...(m.stopped ? { stopped: true } : {}),
    ...(m.origin ? { origin: m.origin } : {}),
    ...(m.durationMs !== undefined ? { durationMs: m.durationMs } : {}),
    ...(m.usage ? { usage: m.usage } : {}),
    ...(m.trace?.length ? { trace: m.trace } : {}),
    ...(m.images?.length
      ? {
          images: m.images.map(({ source, url }) => ({
            ...(source ? { source } : {}),
            ...(url ? { url } : {}),
          })),
        }
      : {}),
    ...(m.sources?.length
      ? {
          sources: m.sources.map(({ n, title, path, page }) => ({
            n,
            title,
            path,
            ...(page !== undefined ? { page } : {}),
          })),
        }
      : {}),
  };
}

/** 加载要导出的会话元数据与标准化消息列表 */
export async function loadExportSource(
  store: ConversationStore,
  sourceId: string,
): Promise<ExportSource> {
  const meta = store.get(sourceId);
  if (!meta) throw new Error(t('ui.cli-monitor.conversation-not-found'));
  let title = meta.name ? t(meta.name) : t('ui.chat-settings.new-chat');

  if (meta.tabId) {
    const [list, tabsState] = await Promise.all([
      harnessClient.tabMessages(meta.tabId),
      harnessClient.tabs().catch(() => null),
    ]);
    const liveTab = tabsState?.tabs.find((x) => x.id === meta.tabId);
    if (liveTab?.title) title = liveTab.title;
    const messages: ExportMessage[] = list.map((m) => ({
      id: m.id,
      role: m.role,
      content: m.error ? '' : m.content,
      timestamp: m.timestamp,
      ...(m.model ? { model: m.model } : {}),
      ...(m.responseModel ? { responseModel: m.responseModel } : {}),
      ...(m.error ? { error: m.content || t('ui.model-quality.error') } : {}),
      ...(m.stopped ? { stopped: true } : {}),
      ...(m.origin ? { origin: m.origin } : {}),
      ...(m.durationMs !== undefined ? { durationMs: m.durationMs } : {}),
      ...(m.usage ? { usage: m.usage } : {}),
      ...(m.trace?.length ? { trace: m.trace } : {}),
      ...(m.images?.length
        ? {
            images: m.images.map(({ name, source, path, url }) => ({
              ...(name ? { name } : {}),
              ...(source ? { source } : {}),
              ...(path ? { path } : {}),
              ...(url ? { url } : {}),
            })),
          }
        : {}),
    }));
    return {
      id: meta.id,
      title,
      backend: meta.backend,
      createdAt: meta.createdAt,
      updatedAt: meta.updatedAt,
      messages,
    };
  }

  const raw = await store.loadMessages(sourceId);
  const messages = raw
    .filter((m) => !m.hidden && !m.steer && m.role !== 'system')
    .map(sanitizeChatMessage);
  return {
    id: meta.id,
    title,
    backend: meta.backend,
    ...(meta.runtimeBackend ? { runtimeBackend: meta.runtimeBackend } : {}),
    createdAt: meta.createdAt,
    updatedAt: meta.updatedAt,
    messages,
  };
}

/** 去重工具轨迹：同一 callId 只保留最终状态，保持首次出现顺序 */
function collapseTraceEvents(trace: readonly HarnessTraceEvent[]): HarnessTraceEvent[] {
  const out: HarnessTraceEvent[] = [];
  const toolIndexById = new Map<string, number>();
  for (const ev of trace) {
    if (ev.type !== 'agent-text' && ev.type !== 'agent-input' && ev.type !== 'interject') {
      if ('parentId' in ev && ev.parentId) continue;
    }
    if (ev.type === 'tool' && ev.id) {
      const idx = toolIndexById.get(ev.id);
      if (idx !== undefined) {
        out[idx] = ev;
        continue;
      }
      toolIndexById.set(ev.id, out.length);
    }
    out.push(ev);
  }
  return out;
}

function formatTraceBlocks(trace: readonly HarnessTraceEvent[]): string[] {
  const blocks: string[] = [];
  for (const ev of collapseTraceEvents(trace)) {
    if (ev.type === 'thinking') {
      const body = ev.text.trim();
      if (!body) continue;
      blocks.push(
        `<details>\n<summary>${t('ui.devtools.thinking')}</summary>\n\n${body}\n\n</details>`,
      );
    } else if (ev.type === 'tool') {
      const label = ev.title || ev.name;
      const parts: string[] = [];
      if (ev.detail) parts.push(`- ${ev.detail}`);
      if (ev.input) parts.push('```text\n' + ev.input.trim() + '\n```');
      if (ev.output) parts.push('```text\n' + ev.output.trim() + '\n```');
      const inner = parts.length > 0 ? `\n\n${parts.join('\n\n')}\n\n` : '\n\n';
      blocks.push(
        `<details>\n<summary>${t('ui.cli-monitor.export-tool-call', label, ev.status)}</summary>${inner}</details>`,
      );
    } else if (ev.type === 'plan' && ev.entries.length > 0) {
      const lines = ev.entries.map((entry) => {
        const mark = entry.status === 'completed' ? 'x' : ' ';
        return `- [${mark}] ${entry.content}`;
      });
      blocks.push(`**${t('ui.usage-tools.plan-title')}**\n\n${lines.join('\n')}`);
    }
  }
  return blocks;
}

/** 格式化为适合阅读与分享的 Markdown 文档 */
export function formatConversationMarkdown(
  source: ExportSource,
  opts: Pick<ExportOptions, 'includeTrace' | 'includeMeta'>,
  now = Date.now(),
): string {
  const includeMeta = opts.includeMeta !== false;
  const includeTrace = Boolean(opts.includeTrace);
  const sections: string[] = [`# ${source.title}`];

  if (includeMeta) {
    const base = backendLabel(source.backend);
    const runtime =
      source.runtimeBackend &&
      source.runtimeBackend !== 'api' &&
      source.runtimeBackend !== source.backend
        ? ` (${backendLabel(source.runtimeBackend)})`
        : '';
    sections.push(
      [
        `- **${t('ui.cli-monitor.export-meta-exported-at')}**: ${new Date(now).toLocaleString()}`,
        `- **${t('ui.cli-monitor.export-meta-backend')}**: ${base}${runtime}`,
        `- **${t('ui.cli-monitor.export-meta-messages')}**: ${source.messages.length}`,
      ].join('\n'),
    );
    sections.push('---');
  }

  for (const m of source.messages) {
    const roleLabel =
      m.origin === 'compaction'
        ? t('ui.cli-monitor.export-role-compaction')
        : m.role === 'user'
          ? t('ui.slash-commands.user')
          : t('ui.media.source-assistant');

    const headerParts = [roleLabel];
    if (includeMeta) {
      if (m.timestamp) headerParts.push(new Date(m.timestamp).toLocaleString());
      if (m.model) {
        const modelText =
          m.responseModel && m.responseModel !== m.model
            ? `${m.model} (${m.responseModel})`
            : m.model;
        headerParts.push(modelText);
      }
    }

    const msgParts: string[] = [`## ${headerParts.join(' · ')}`];
    if (m.images?.length) {
      const placeholder = t('ui.providers-schedule.image');
      msgParts.push(
        m.images.map((img) => `- [${placeholder}${img.name ? `: ${img.name}` : ''}]`).join('\n'),
      );
    }
    if (includeTrace && m.trace?.length) {
      msgParts.push(...formatTraceBlocks(m.trace));
    }
    const text = m.content.trim();
    if (text) msgParts.push(text);
    if (m.error) {
      msgParts.push(`> ${t('ui.model-quality.error')}: ${m.error}`);
    }
    if (m.stopped) {
      msgParts.push(`*${t('ui.usage-tools.generation-stopped')}*`);
    }
    if (m.sources?.length) {
      const srcLines = m.sources.map((s) => `- [${s.n}] ${s.title}${s.path ? ` (${s.path})` : ''}`);
      msgParts.push(`**${t('ui.cli-monitor.export-sources')}**\n\n${srcLines.join('\n')}`);
    }
    sections.push(msgParts.join('\n\n'));
  }

  return `${sections.join('\n\n')}\n`;
}

/** 格式化为结构化 JSON 数据（不含内联缩略图 base64 与内部 steps） */
export function formatConversationJson(
  source: ExportSource,
  opts: Pick<ExportOptions, 'includeTrace' | 'includeMeta'>,
  now = Date.now(),
): string {
  const includeMeta = opts.includeMeta !== false;
  const includeTrace = Boolean(opts.includeTrace);
  const messages = source.messages.map((m) => {
    const base: Record<string, unknown> = {
      id: m.id,
      role: m.role,
      content: m.content,
    };
    if (m.origin) base.origin = m.origin;
    if (m.runtimeBackend) base.runtimeBackend = m.runtimeBackend;
    if (m.error) base.error = m.error;
    if (m.stopped) base.stopped = true;
    if (m.images?.length) base.images = m.images;
    if (m.sources?.length) base.sources = m.sources;
    if (includeTrace && m.trace?.length) base.trace = collapseTraceEvents(m.trace);
    if (includeMeta) {
      base.timestamp = m.timestamp;
      if (m.model) base.model = m.model;
      if (m.responseModel) base.responseModel = m.responseModel;
      if (m.durationMs !== undefined) base.durationMs = m.durationMs;
      if (m.usage) base.usage = m.usage;
    }
    return base;
  });

  const payload = {
    version: 1,
    exportedAt: new Date(now).toISOString(),
    conversation: {
      id: source.id,
      title: source.title,
      backend: source.backend,
      ...(source.runtimeBackend ? { runtimeBackend: source.runtimeBackend } : {}),
      createdAt: source.createdAt,
      updatedAt: source.updatedAt,
    },
    messages,
  };
  return `${JSON.stringify(payload, null, 2)}\n`;
}

/** 写入本地文件（桌面端原生保存对话框；无契约传输时退回浏览器 Blob 下载） */
export async function saveExportFile(
  fileName: string,
  format: ExportFormat,
  content: string,
): Promise<ExportConversationResult> {
  if (hasTransport()) {
    const res = await api.conversations.exportFile({ defaultName: fileName, format, content });
    return {
      ok: res.ok,
      ...(res.path ? { path: res.path } : {}),
      fileName,
    };
  }
  const mime = format === 'json' ? 'application/json;charset=utf-8' : 'text/markdown;charset=utf-8';
  const blob = new Blob([content], { type: mime });
  const url = URL.createObjectURL(blob);
  const a = document.createElement('a');
  a.href = url;
  a.download = fileName;
  document.body.appendChild(a);
  a.click();
  a.remove();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
  return { ok: true, fileName };
}

/** 导出指定会话 */
export async function exportConversation(
  store: ConversationStore,
  sourceId: string,
  opts: ExportOptions,
): Promise<ExportConversationResult> {
  const source = await loadExportSource(store, sourceId);
  if (source.messages.length === 0) {
    throw new Error(t('ui.cli-monitor.export-conversation-empty'));
  }
  const now = Date.now();
  const content =
    opts.format === 'json'
      ? formatConversationJson(source, opts, now)
      : formatConversationMarkdown(source, opts, now);
  const fileName = buildExportFileName(source.title, opts.format, now);
  return saveExportFile(fileName, opts.format, content);
}
