import { useCallback, useSyncExternalStore } from 'react';

import {
  getAgentFilter,
  getAgentOrder,
  getCollapsedWorkspaces,
  getGroupByWorkspace,
  getPinnedProjects,
  setAgentFilter as persistAgentFilter,
  setAgentOrder as persistAgentOrder,
  setGroupByWorkspace as persistGroup,
  setProjectPinned,
  setWorkspaceCollapsed as persistCollapsed,
  subscribeConversationListView,
} from '../services/chatPrefs';
import type { ConversationBackend } from '../types/chat';

const EMPTY: readonly string[] = [];
const EMPTY_RECORD: Readonly<Record<string, number>> = {};

/**
 * 会话列表偏好：按项目分组、折叠记录、置顶项目，以及 CLI 模式顶部的 agent 筛选。
 * Agent 筛选是品类内视图（点中某个 CLI agent 只看它的会话），不影响项目树归属。
 */
export function useConversationListView(): {
  /** 会话按工作区分组 */
  groupByWorkspace: boolean;
  setGroupByWorkspace: (on: boolean) => void;
  /** 折叠起来的工作区分组键 */
  collapsedWorkspaces: readonly string[];
  setWorkspaceCollapsed: (key: string, collapsed: boolean) => void;
  /** 置顶的项目映射（projectId → 置顶时间戳） */
  pinnedProjects: Readonly<Record<string, number>>;
  toggleProjectPin: (projectId: string) => void;
  /** CLI 模式：顶部图标条选中的 agent（null = 全部） */
  agentFilter: ConversationBackend | null;
  setAgentFilter: (b: ConversationBackend | null) => void;
  /** CLI 模式：图标条里显示哪些 agent 与顺序（null = 自动取会话多的前 5 个） */
  agentOrder: readonly ConversationBackend[] | null;
  setAgentOrder: (order: readonly ConversationBackend[] | null) => void;
} {
  const groupByWorkspace = useSyncExternalStore(
    subscribeConversationListView,
    getGroupByWorkspace,
    () => true,
  );
  const setGroupByWorkspace = useCallback((on: boolean) => persistGroup(on), []);
  const collapsedWorkspaces = useSyncExternalStore(
    subscribeConversationListView,
    getCollapsedWorkspaces,
    () => EMPTY,
  );
  const setWorkspaceCollapsed = useCallback(
    (key: string, collapsed: boolean) => persistCollapsed(key, collapsed),
    [],
  );
  const pinnedProjects = useSyncExternalStore(
    subscribeConversationListView,
    getPinnedProjects,
    () => EMPTY_RECORD,
  );
  const toggleProjectPin = useCallback((projectId: string) => {
    const pinned = Boolean(getPinnedProjects()[projectId]);
    setProjectPinned(projectId, !pinned);
  }, []);
  const agentFilter = useSyncExternalStore(
    subscribeConversationListView,
    getAgentFilter,
    () => null,
  );
  const setAgentFilter = useCallback((b: ConversationBackend | null) => persistAgentFilter(b), []);
  const agentOrder = useSyncExternalStore(subscribeConversationListView, getAgentOrder, () => null);
  const setAgentOrder = useCallback(
    (order: readonly ConversationBackend[] | null) => persistAgentOrder(order),
    [],
  );
  return {
    groupByWorkspace,
    setGroupByWorkspace,
    collapsedWorkspaces,
    setWorkspaceCollapsed,
    pinnedProjects,
    toggleProjectPin,
    agentFilter,
    setAgentFilter,
    agentOrder,
    setAgentOrder,
  };
}
