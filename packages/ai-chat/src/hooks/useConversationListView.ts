import { useCallback, useSyncExternalStore } from 'react';

import {
  getCollapsedWorkspaces,
  getGroupByWorkspace,
  getPinnedProjects,
  setGroupByWorkspace as persistGroup,
  setProjectPinned,
  setWorkspaceCollapsed as persistCollapsed,
  subscribeConversationListView,
} from '../services/chatPrefs';

const EMPTY: readonly string[] = [];
const EMPTY_RECORD: Readonly<Record<string, number>> = {};

/**
 * 会话列表偏好：按项目分组、折叠记录、置顶项目。
 * 端点（agent）不再是侧栏维度——项目树全项目唯一，没有「全部 / 按端」与端点筛选。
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
  return {
    groupByWorkspace,
    setGroupByWorkspace,
    collapsedWorkspaces,
    setWorkspaceCollapsed,
    pinnedProjects,
    toggleProjectPin,
  };
}
