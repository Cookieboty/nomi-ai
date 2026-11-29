/**
 * 工具名称分类、分桶规则以及单次调用的可读摘要（动词 / 目标 / 命令提取）。
 */
import { t } from '@nomi-ai/ui';

import {
  COMMAND_KEYS,
  extractCommandDesc,
  extractLineRangeSuffix,
  extractPrefixedTitlePath,
  extractWebQueryFromTitle,
  firstLineOf as firstLine,
  parseJsonObject as parseInput,
  PATH_KEYS,
  PATTERN_KEYS,
  pickFirstString as firstString,
  shortPath,
} from '../focusSummary';

import type { Bucket, ToolCall, ToolKind } from './types';

// ───────────────────────── 分类 / 摘要 ─────────────────────────

const KIND_TABLE: Record<ToolKind, readonly string[]> = {
  read: [
    'read',
    'read_file',
    'readfile',
    'view',
    'view_file',
    'cat',
    'open_file',
    'notebookread',
    'fs_read_text',
    'fs_stat',
    'fs_summarize',
    'clipboard_read',
    'skill_read',
    'skill_read_ref',
  ],
  search: [
    'grep',
    'glob',
    'search',
    'ripgrep',
    'rg',
    'find',
    'search_files',
    'file_search',
    'codebase_search',
    'grep_search',
    'search_code',
    'fs_search',
    'knowledge_search',
    'memory_search',
    'memory_recall',
  ],
  list: [
    'ls',
    'list_dir',
    'list_directory',
    'list_files',
    'listdir',
    'tree',
    'read_dir',
    'fs_list',
    'computer_list_apps',
    'reminder_list',
  ],
  edit: [
    'edit',
    'multiedit',
    'multi_edit',
    'str_replace',
    'str_replace_editor',
    'str_replace_based_edit_tool',
    'edit_file',
    'apply_patch',
    'patch',
    'notebookedit',
    'file_change',
    'replace',
    'replace_in_file',
    'fs_edit',
    'fs_move',
    'fs_copy',
    'fs_trash',
    'undo_last',
  ],
  write: [
    'write',
    'write_file',
    'writefile',
    'create_file',
    'create',
    'fs_write_text',
    'fs_mkdir',
    'clipboard_write',
  ],
  command: [
    'bash',
    'shell',
    'sh',
    'exec',
    'run_command',
    'run_shell_command',
    'run_terminal_cmd',
    'terminal',
    'execute',
    'execute_command',
    'powershell',
    'local_shell',
    'bashoutput',
    'killshell',
    'workspace_run',
    'code_run',
  ],
  subagent: [
    // Nomi 派给 agent 的子任务（docs/development/coding-agents.md）：时间线里显示成子任务卡片
    'delegate_to_cli',
    // 派给后台的 Nomi（docs/features/scheduling-calendar.md）
    'delegate_to_nomi',
    'task',
    'agent',
    'spawn_subagent',
    'subagent',
    'subagent_fork',
    'delegate',
    'spawn_agent',
    'dispatch_agent',
    'invoke_agent',
    'invoke_subagent',
  ],
  web: [
    'websearch',
    'web_search',
    'webfetch',
    'web_fetch',
    'fetch',
    'fetch_url',
    'browser',
    'browser_open',
    'browser_read',
    'browser_click',
    'browser_type',
    'browser_close',
  ],
  todo: [
    'todowrite',
    'todo_write',
    'todo',
    'update_plan',
    'update_steps',
    'plan',
    'exitplanmode',
    'taskcreate',
    'taskupdate',
  ],
  other: [],
};

const KIND_BY_NAME = new Map<string, ToolKind>();
for (const [kind, names] of Object.entries(KIND_TABLE) as Array<[ToolKind, readonly string[]]>)
  for (const n of names) KIND_BY_NAME.set(n, kind);

/** `mcp__server__tool` / `server.tool` → 取最后一段；统一小写 */
export function baseToolName(name: string): string {
  const parts = name.split(/__|\./).filter(Boolean);
  return (parts[parts.length - 1] ?? name).toLowerCase();
}

export function classifyTool(name: string): ToolKind {
  const lower = name.toLowerCase();
  return KIND_BY_NAME.get(lower) ?? KIND_BY_NAME.get(baseToolName(name)) ?? 'other';
}

export function bucketOf(kind: ToolKind): Bucket {
  switch (kind) {
    case 'read':
    case 'search':
    case 'list':
    case 'web':
      return 'explore';
    case 'command':
      return 'command';
    case 'edit':
    case 'write':
      return 'edit';
    default:
      return 'other';
  }
}

export interface CallDescription {
  kind: ToolKind;
  /** 动作（已翻译）：读取 / 搜索 / 运行命令 … */
  verb: string;
  /** 对象：路径 / 模式 / 命令 / 工具名；等宽显示（若 desc 为 true 则用自然语言字体） */
  target?: string;
  /** 是否为人类可读命令简述 */
  desc?: boolean;
}

export function describeCall(call: ToolCall): CallDescription {
  const kind = classifyTool(call.name);
  const o = parseInput(call.input);
  const path = firstString(o, PATH_KEYS);
  const pattern = firstString(o, PATTERN_KEYS);
  const trimTarget = (s: string, n = 120) => (s.length > n ? `${s.slice(0, n)}…` : s);
  switch (kind) {
    case 'read': {
      const targetPath = path ?? extractPrefixedTitlePath(call.title, 'File ');
      const lineSuffix = targetPath ? extractLineRangeSuffix(o) : '';
      return {
        kind,
        verb: t('ui.chat-settings.read'),
        target: targetPath ? `${shortPath(targetPath)}${lineSuffix}` : undefined,
      };
    }
    case 'search': {
      const target = pattern
        ? trimTarget(pattern, 80)
        : path
          ? shortPath(path)
          : call.title && call.title !== call.name
            ? trimTarget(call.title, 80)
            : undefined;
      return {
        kind,
        verb: t('ui.knowledge-local.search-action'),
        target,
      };
    }
    case 'list': {
      const dirPath = path ?? extractPrefixedTitlePath(call.title, 'Directory ');
      return {
        kind,
        verb: t('ui.usage-tools.list'),
        target: dirPath ? shortPath(dirPath) : undefined,
      };
    }
    case 'edit':
      return {
        kind,
        verb: t('ui.foundation.edit'),
        target: path ? shortPath(path) : changePath(o),
      };
    case 'write':
      return {
        kind,
        verb: t('ui.chat-settings.write'),
        target: path ? shortPath(path) : undefined,
      };
    case 'command': {
      const desc = extractCommandDesc(call);
      if (desc) {
        return {
          kind,
          verb: t(
            call.status === 'running'
              ? 'ui.slash-commands.running'
              : 'ui.usage-tools.ran-command-desc',
          ),
          target: trimTarget(desc),
          desc: true,
        };
      }
      const cmd = firstString(o, COMMAND_KEYS) ?? (call.input && !o ? call.input : undefined);
      return {
        kind,
        verb: t('ui.usage-tools.run-command'),
        target: cmd ? trimTarget(firstLine(cmd)) : undefined,
      };
    }
    case 'subagent': {
      const d = firstString(o, [
        'Role',
        'role',
        'description',
        'Description',
        'Prompt',
        'prompt',
        'task',
        'Task',
        'message',
        'goal',
      ]);
      return {
        kind,
        verb: t('ui.usage-tools.subagent'),
        target: d ? trimTarget(firstLine(d), 100) : undefined,
      };
    }
    case 'web': {
      const url = firstString(o, ['url']);
      if (url) return { kind, verb: t('ui.usage-tools.open'), target: trimTarget(url, 100) };
      if (baseToolName(call.name).startsWith('browser_')) {
        const selector = firstString(o, ['selector', 'text']);
        return {
          kind,
          verb: t('ui.usage-tools.open'),
          target: selector ? `${call.name} · ${trimTarget(firstLine(selector), 80)}` : call.name,
        };
      }
      const webQ = pattern ?? extractWebQueryFromTitle(call.title);
      return {
        kind,
        verb: t('ui.usage-tools.search-the-web'),
        target: webQ ? trimTarget(webQ, 80) : undefined,
      };
    }
    case 'todo':
      return { kind, verb: t('ui.usage-tools.update-task-list') };
    default: {
      const hint = path ?? pattern ?? firstString(o, COMMAND_KEYS);
      return {
        kind,
        verb: t('ui.usage-tools.call'),
        target: hint ? `${call.name} · ${trimTarget(firstLine(hint), 60)}` : call.name,
      };
    }
  }
}

function changePath(o: Record<string, unknown> | null): string | undefined {
  const ch = o?.changes;
  if (Array.isArray(ch) && ch.length) {
    const first = (ch[0] as { path?: unknown }).path;
    const name = typeof first === 'string' ? shortPath(first) : undefined;
    return name && ch.length > 1 ? `${name} +${ch.length - 1}` : name;
  }
  return undefined;
}

export function commandOf(call: ToolCall): string | undefined {
  const o = parseInput(call.input);
  return firstString(o, COMMAND_KEYS) ?? (!o && call.input ? call.input : undefined);
}
