/**
 * 工具轨迹核心类型定义（无运行时依赖）。
 */
import type { PlanEntry } from '../../services/harnessClient';

export type ToolKind =
  'read' | 'search' | 'list' | 'edit' | 'write' | 'command' | 'subagent' | 'web' | 'todo' | 'other';

export type CallStatus = 'running' | 'done' | 'error';

export interface ToolCall {
  id: string;
  name: string;
  status: CallStatus;
  title?: string;
  input?: string;
  output?: string;
  startedAt?: number;
  endedAt?: number;
  parentId?: string;
}

export type TraceEntry =
  | {
      type: 'thinking';
      id: string;
      text: string;
      at?: number;
      lastAt?: number;
      explicitEnd?: number;
      textAt?: number;
    }
  | { type: 'tool'; call: ToolCall; textAt?: number }
  /** 一轮进行中用户插入的消息 */
  | { type: 'interject'; id: string; text: string; at?: number; textAt?: number }
  /** 结构化执行计划（同一 planId 就地覆盖为最新快照，保留首条位置） */
  | {
      type: 'plan';
      id: string;
      planId?: string;
      entries: PlanEntry[];
      markdown?: string;
      uri?: string;
      at?: number;
      textAt?: number;
    };

/** 分组桶：同桶的连续调用折叠成一组 */
export type Bucket = 'explore' | 'command' | 'edit' | 'other';

export type TimelineItem =
  | {
      type: 'thinking';
      id: string;
      text: string;
      running: boolean;
      /** 思考开始（首个片段到达）与结束（下一步开始 / 整轮结束）；缺数据时不显示秒数 */
      startedAt?: number;
      endedAt?: number;
    }
  | { type: 'call'; call: ToolCall }
  /** 用户在这一轮中途插入的消息 */
  | { type: 'interject'; id: string; text: string; at?: number }
  /** 阶段焦点声明（来自 update_focus，用于切分多阶段折叠栏或展示焦点标题） */
  | { type: 'focus'; id: string; text: string; at?: number }
  /** 结构化执行计划卡片 */
  | {
      type: 'plan';
      id: string;
      planId?: string;
      entries: PlanEntry[];
      markdown?: string;
      uri?: string;
      at?: number;
    }
  | { type: 'group'; id: string; bucket: Bucket; calls: ToolCall[] }
  | { type: 'subagent'; call: ToolCall; children: TimelineItem[] };
