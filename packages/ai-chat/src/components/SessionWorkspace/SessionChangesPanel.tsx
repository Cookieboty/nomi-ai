/**
 * Codex 右栏：「改动 · 文件」两视图。
 * 改动：git 仓库里以 `git status` / `git diff` 为准，本会话助手改过的文件带标记；项目有多个文件夹时每个仓库一段
 * （RepoGitSection；同一个仓库的多个文件夹合成一段）。一个文件夹下直接子目录各自是 git 仓库（一个目录放了多个项目）时，
 * 按这些子仓库分段（各自的分支与改动），父文件夹自己也是仓库且有自身改动时再单独一段。
 * 都不是 git 仓库（或读不到）时退回本会话变更树。
 * 文件：一个文件夹时就是它的目录树；多个时每个文件夹一个顶层节点（主文件夹默认展开）。中栏 Diff 见 CenterChangesHost。
 */
import { t, useLocale, useTabIndicator } from '@nomi-ai/ui';
import {
  IconArrowsMaximize as Expand,
  IconFolder as FolderTree,
  IconLayoutSidebarRightCollapse as PanelRightClose,
  IconRefresh as RefreshCw,
  IconRobot as Bot,
  IconSearch as Search,
} from '@tabler/icons-react';
import React, { useCallback, useDeferredValue, useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';

import { useResourceContext } from '../../contexts/ResourceContext';
import { harnessClient, type WorkspaceTreeNode } from '../../services/harnessClient';
import type { ConvMessage } from '../../types/conversation';
import { shouldIgnoreEscape } from '../../utils/keyboard';
import { workspaceFileHref } from '../../utils/resourceLinks';
import {
  aggregateSessionChanges,
  buildChangeFileTree,
  locateChangeMessage,
  mergeWorkspaceAndChanges,
  projectNameFromCwd,
  summarizeChanges,
  type ChangeEntry,
  type ChangeTreeNode,
} from '../../utils/sessionChanges';
import { rootOf, workspaceKey } from '../../utils/workspacePath';

import { ChangeFileTree } from './ChangeFileTree';
import { useChangesUi } from './ChangesUiContext';
import { FileReview, type ReviewFile } from './FileReview';
import { RepoGitSection, relOf, type RepoReport } from './RepoGitSection';
import styles from './SessionWorkspace.module.css';
import pane from './WorkspacePane.module.css';

type View = 'changes' | 'workspace';
const sep = (root: string) => (root.includes('\\') && !root.includes('/') ? '\\' : '/');
const joinPath = (root: string, rel: string) =>
  `${root.replace(/[\\/]+$/, '')}${sep(root)}${rel.replace(/^[\\/]+/, '')}`;
/** 上一级目录（根目录时返回自己） */
const parentDirOf = (p: string) => {
  const norm = p.replace(/[\\/]+$/, '');
  const i = Math.max(norm.lastIndexOf('/'), norm.lastIndexOf('\\'));
  if (i > 0) return norm.slice(0, i);
  return i === 0 ? sep(p) : norm || p;
};
/** 路径是否在 dir 里（相等或在它下面） */
const inSub = (path: string, dir: string) => {
  const f = path.replace(/\\/g, '/');
  const k = dir.replace(/\\/g, '/').replace(/\/+$/, '');
  return f === k || f.startsWith(`${k}/`);
};
/** 多个文件夹：本会话变更按所在文件夹分开（都不在的算主文件夹的） */
const groupChanges = (changes: readonly ChangeEntry[], fds: readonly string[]) => {
  const m = new Map<string, ChangeEntry[]>(fds.map((r) => [r, []]));
  for (const c of changes) {
    const r = rootOf(fds, c.file) ?? fds[0];
    if (r) m.get(r)!.push(c);
  }
  return m;
};

/** 磁盘树（相对路径）的路径换成绝对路径：多个文件夹时节点要能区分是哪个文件夹的 */
const absTree = (nodes: readonly ChangeTreeNode[], root: string): ChangeTreeNode[] =>
  nodes.map((n) =>
    n.kind === 'dir'
      ? { ...n, path: joinPath(root, n.path), children: absTree(n.children, root) }
      : n.entry
        ? n
        : { ...n, path: joinPath(root, n.path) },
  );

export const SessionChangesPanel: React.FC<{
  messages: readonly ConvMessage[];
  /** 工作目录（项目的主文件夹 / agent 标签的目录） */
  cwd?: string | null;
  /** 项目的全部文件夹（工作目录在前）；不给 = 只有 cwd */
  roots?: readonly string[] | null;
  /** 整页右栏全高模式 */
  rail?: boolean;
  /** 当前标签正在跑：跑完后自动刷新 git 状态 */
  busy?: boolean;
  /** 收起右栏（与顶栏开关同一状态） */
  onClose?: () => void;
  /** 锁在某一个视图（变更 / 打开文件标签里用，不再显示「改动 · 文件」切换） */
  lockedView?: View;
}> = ({ messages, cwd, roots: rootsProp, rail = false, busy = false, onClose, lockedView }) => {
  const [view, setView] = useState<View>(lockedView ?? 'changes');
  if (lockedView && view !== lockedView) setView(lockedView);
  const locale = useLocale();
  const { listRef: viewSegRef, indicator: viewSegIndicator } = useTabIndicator<HTMLDivElement>(
    `${view}\0${locale}`,
  );
  const [onlySession, setOnlySession] = useState(false);
  const [previewKey, setPreviewKey] = useState<string | null>(null);
  const [selectedFile, setSelectedFile] = useState<string | null>(null);
  const [filter, setFilter] = useState('');
  /** 全树可能有上万个文件：过滤用延迟值，输入框不被整树重渲染卡住 */
  const treeFilter = useDeferredValue(filter);
  const [badgePulse, setBadgePulse] = useState(false);
  /** 每个文件夹的磁盘树（相对路径） */
  const [diskTrees, setDiskTrees] = useState<Record<string, WorkspaceTreeNode[]>>({});
  const [diskBusy, setDiskBusy] = useState(false);
  const [diskErr, setDiskErr] = useState<string | null>(null);
  const [openDiskPaths, setOpenDiskPaths] = useState<string[]>([]);
  /** 标题栏「刷新」：各仓库段据此重读 git 与分支 */
  const [nonce, setNonce] = useState(0);
  /** 各仓库段报上来的状态 */
  const [reports, setReports] = useState<Record<string, RepoReport>>({});
  /** 一个文件夹下直接子目录各自是 git 仓库：fd → 子仓库（空 = 不按子仓库分段） */
  const [nested, setNested] = useState<Record<string, string[]>>({});
  /** 各段的展开 / 收起：换文件夹不丢，默认展开 */
  const [collapsed, setCollapsed] = useState<Record<string, boolean>>({});
  const [nestedScan, setNestedScan] = useState(0);
  const prevCount = useRef(0);
  const panelRef = useRef<HTMLElement>(null);
  const resource = useResourceContext();
  const { workbench, closeWorkbench, openDetail, openWorkbench, setPreviewOpen, previewSlot } =
    useChangesUi();

  const roots = useMemo(() => {
    const list = (rootsProp?.length ? [...rootsProp] : cwd ? [cwd] : []).filter(Boolean);
    return list.filter((r, i) => list.findIndex((x) => workspaceKey(x) === workspaceKey(r)) === i);
  }, [rootsProp, cwd]);
  const rootsKey = roots.join('\0');
  /** 是否已经问过内核子仓库（wails 传输没有这个查询时，问完仍为空就不一直等） */
  const [nestedAsked, setNestedAsked] = useState<Record<string, boolean>>({});
  const multi = roots.length > 1;
  const primary = roots[0] ?? null;
  // 文件夹变了：旧的状态不带过来
  const [reportsFor, setReportsFor] = useState(rootsKey);
  if (reportsFor !== rootsKey) {
    setReportsFor(rootsKey);
    setReports({});
    setDiskTrees({});
  }
  const onReport = useCallback(
    (root: string, r: RepoReport) => setReports((m) => (m[root] === r ? m : { ...m, [root]: r })),
    [],
  );
  const prevNested = useRef<Record<string, string[]>>({});
  if (prevNested.current !== nested) prevNested.current = nested;
  // 一个目录里放了多个项目：问内核这些文件夹的直接子目录里各自是 git 仓库的有哪些（重启后、刷新时重扫）
  const projectRef = useRef<string | null>(null);
  useEffect(() => {
    if (lockedView === 'workspace' || !roots.length) return;
    // 换了项目 / 文件夹：上一次的扫描结果不算（不让新文件夹等旧结果）
    if (projectRef.current !== rootsKey) {
      projectRef.current = rootsKey;
      setNested({});
      setNestedAsked({});
    }
    let alive = true;
    const same = (a: readonly string[] | undefined, b: readonly string[]) =>
      !!a && a.length === b.length && a.every((x, i) => x === b[i]);
    void Promise.all(
      roots.map(async (r) => {
        try {
          return [r, await harnessClient.gitRepos(r)] as const;
        } catch {
          // 读不到时沿用上一次的结果（别把已有的子仓库段撤掉）
          return [r, prevNested.current[r] ?? []] as const;
        }
      }),
    ).then((got) => {
      if (!alive) return;
      setNestedAsked((m) => {
        const next = { ...m };
        for (const [r] of got) next[r] = true;
        return next;
      });
      setNested((prev) => {
        const next: Record<string, string[]> = {};
        let changed = false;
        for (const [r, list] of got) {
          next[r] = list;
          if (!same(prev[r], list)) changed = true;
        }
        return changed ? next : prev;
      });
    });
    return () => {
      alive = false;
    };
  }, [rootsKey, nestedScan]); // eslint-disable-line react-hooks/exhaustive-deps -- roots 由 rootsKey 决定，lockedView 只决定是否扫

  const changes = useMemo(() => aggregateSessionChanges(messages), [messages]);
  const changeByFile = useMemo(() => new Map(changes.map((c) => [c.file, c])), [changes]);
  /** 本会话变更按所在文件夹分开（都不在的算主文件夹的）：父文件夹再把它的全部子仓库合进来 */
  const changesByRoot = useMemo(() => {
    const m = groupChanges(changes, roots);
    for (const r of roots) {
      const subs = nested[r];
      if (!subs?.length) continue;
      m.set(
        r,
        changes.filter(
          (c) => rootOf(roots, c.file) === r || subs.some((sub) => inSub(c.file, sub)),
        ),
      );
    }
    return m;
  }, [changes, roots, nested]);
  /** 这个文件夹下已知的直接子 git 仓库（内核在不足两个时返回空） */
  const subsOf = (r: string) => nested[r] ?? [];
  const normPath = (p: string) => p.replace(/\\/g, '/').replace(/\/+$/, '');
  /** git status 里的这一项是不是某个嵌套仓库目录本身（或它里面的路径） */
  const isNestedRepoEntry = (
    parentDir: string,
    gitRoot: string,
    file: string,
    subs: readonly string[],
  ) => {
    const rel = normPath(relOf(gitRoot, file));
    const subRelOf = (sub: string) => {
      const byRoot = normPath(relOf(gitRoot, sub));
      if (byRoot !== normPath(sub)) return byRoot;
      return normPath(relOf(parentDir, sub));
    };
    return subs.some((sub) => {
      const subRel = subRelOf(sub);
      return rel === subRel || (!!subRel && rel.startsWith(`${subRel}/`));
    });
  };
  /**
   * 画出来的分段。父文件夹始终挂着（好报告 git 状态），但不一定画出来：
   * 父文件夹不是仓库、或它自己的改动全是子仓库目录时，只画子仓库。
   * 没有多个子仓库时，照常画这个文件夹本身。
   */
  const visibleOf = (r: string): string[] => {
    const subs = subsOf(r);
    if (!subs.length) return [r];
    const rep = reports[r];
    const parentIsGit = rep?.state === 'git';
    const root = rep?.gitRoot ?? r;
    const paths = rep?.paths ?? [];
    const own =
      parentIsGit &&
      (paths.length ? paths.some((p) => !isNestedRepoEntry(r, root, p, subs)) : !!rep?.files);
    // 只有一个子仓库、父目录没有别的改动：不分段，照常显示这个文件夹
    if (subs.length < 2 && !own) return [r];
    if (!rep || rep.state === 'loading') return subs.length >= 2 ? subs : [r];
    if (!parentIsGit) return subs.length >= 2 ? subs : [r];
    return own ? [r, ...subs] : subs;
  };
  const collect = (pick: (r: string) => string[]) => {
    const seen = new Set<string>();
    const out: string[] = [];
    for (const r of roots) {
      for (const d of pick(r)) {
        const k = workspaceKey(d);
        if (seen.has(k)) continue;
        seen.add(k);
        out.push(d);
      }
    }
    return out;
  };
  /** 挂载的段：每个文件夹本身 + 它的子仓库。父文件夹即使不画，也挂着以便报告状态 */
  const mounted = useMemo(() => {
    if (lockedView === 'workspace') return [];
    return collect((r) => [r, ...subsOf(r)]);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- collect / subsOf 读的就是这些值
  }, [rootsKey, nested, lockedView]);
  const fds = useMemo(() => {
    if (lockedView === 'workspace') return [];
    return collect(visibleOf);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- visibleOf 读的就是这些值
  }, [rootsKey, nested, reports, lockedView]);
  const label = (r: string) => projectNameFromCwd(r);
  /** 段头：和别的文件夹同名时带上父文件夹名（一个目录里多个项目各叫 src / api 时也分得清） */
  const sectionLabel = (fd: string) => {
    const name = label(fd);
    const parent = parentDirOf(fd);
    return fds.some((x) => x !== fd && label(x) === name && parentDirOf(x) !== parent)
      ? `${label(parent)}/${name}`
      : name;
  };
  const wrapRoots = (build: (root: string) => ChangeTreeNode[]): ChangeTreeNode[] =>
    roots.map((r, i) => ({
      kind: 'dir' as const,
      name: label(r),
      path: r,
      title: r,
      open: i === 0,
      children: build(r),
    }));
  const changedTree = useMemo(
    () =>
      multi
        ? wrapRoots((r) =>
            buildChangeFileTree(changesByRoot.get(r) ?? [], { cwd: r, compact: true }),
          )
        : buildChangeFileTree(changes, { cwd, compact: true }),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- wrapRoots 只读 roots
    [changes, cwd, multi, changesByRoot, rootsKey],
  );
  const workspaceTree = useMemo(
    () =>
      multi
        ? wrapRoots((r) =>
            absTree(
              mergeWorkspaceAndChanges(
                diskTrees[r] ?? [],
                lockedView === 'workspace' ? [] : (changesByRoot.get(r) ?? []),
                r,
              ),
              r,
            ),
          )
        : mergeWorkspaceAndChanges(
            diskTrees[primary ?? ''] ?? [],
            lockedView === 'workspace' ? [] : changes,
            cwd,
          ),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- wrapRoots 只读 roots
    [diskTrees, changes, cwd, lockedView, multi, changesByRoot, primary, rootsKey],
  );
  const project = projectNameFromCwd(cwd);

  const refreshDisk = useCallback(async () => {
    if (!roots.length) {
      setDiskTrees({});
      setDiskErr(null);
      return;
    }
    setDiskBusy(true);
    try {
      const got = await Promise.all(
        roots.map(async (r) => {
          try {
            const res = await harnessClient.workspaceList(r);
            return [r, res] as const;
          } catch (e) {
            return [
              r,
              { ok: false, error: e instanceof Error ? e.message : String(e) } as {
                ok: false;
                error: string;
                entries?: WorkspaceTreeNode[];
              },
            ] as const;
          }
        }),
      );
      const next: Record<string, WorkspaceTreeNode[]> = {};
      let err: string | null = null;
      for (const [r, res] of got) {
        if (res.ok) next[r] = res.entries ?? [];
        // 只有一个文件夹时读不出来就显示原因；多个时读不出来的那个文件夹是空的
        else if (!multi) err = res.error || t('ui.slash-commands.failed-to-read');
        else next[r] = [];
      }
      setDiskTrees(next);
      setDiskErr(err);
    } finally {
      setDiskBusy(false);
    }
  }, [rootsKey, multi]); // eslint-disable-line react-hooks/exhaustive-deps -- roots 由 rootsKey 决定

  useEffect(() => {
    if (view === 'workspace') void refreshDisk();
  }, [refreshDisk, view]);

  useEffect(() => {
    if (changes.length > prevCount.current) {
      setView('changes');
      setBadgePulse(true);
      const tmr = window.setTimeout(() => setBadgePulse(false), 1200);
      prevCount.current = changes.length;
      return () => clearTimeout(tmr);
    }
    prevCount.current = changes.length;
  }, [changes.length]);

  // 各段（每个文件夹和它的子仓库）的状态：有一个是 git 仓库就按 git 显示；同一个仓库（gitRoot 相同）只留第一段
  const repoStates = fds.map((r) => reports[r]);
  const gitRepos = fds.filter((r) => reports[r]?.state === 'git');
  const dupOf = (r: string) => {
    const root = reports[r]?.gitRoot;
    if (!root) return false;
    const first = gitRepos.find((x) => reports[x]?.gitRoot === root);
    return first !== undefined && first !== r;
  };
  const shownRepos = gitRepos.filter((r) => !dupOf(r));
  const source: 'git' | 'session' | 'loading' =
    shownRepos.length > 0
      ? 'git'
      : fds.length && repoStates.some((x) => !x || x.state === 'loading')
        ? 'loading'
        : roots.some((r) => !nestedAsked[r])
          ? 'loading'
          : 'session';
  const gitTotals = shownRepos.reduce(
    (a, r) => {
      const x = reports[r]!;
      return {
        files: a.files + x.files,
        added: a.added + x.added,
        removed: a.removed + x.removed,
        sessionInGit: a.sessionInGit + x.sessionInGit,
      };
    },
    { files: 0, added: 0, removed: 0, sessionInGit: 0 },
  );
  const summary = source === 'git' ? gitTotals : summarizeChanges(changes);

  // 未提交 / 磁盘文件的预览显示在中栏（右栏只导航）；本会话变更走 workbench
  const previewing =
    !!previewKey &&
    (view === 'changes'
      ? source === 'git' && previewKey.startsWith('g:')
      : previewKey.startsWith('d:'));
  useEffect(() => {
    setPreviewOpen(previewing);
  }, [previewing, setPreviewOpen]);
  useEffect(() => () => setPreviewOpen(false), [setPreviewOpen]);

  /** 本会话变更与磁盘文件的预览（git 的由各仓库段自己画） */
  const previewFiles: ReviewFile[] = useMemo(() => {
    const where = (p: string) => (multi ? { cwds: [rootOf(roots, p) ?? primary!] } : {});
    const fromChanges = changes.map((c) => ({
      key: `c:${c.file}`,
      path: c.file,
      letter: c.letter,
      added: c.added,
      removed: c.removed,
      change: c,
      ...where(c.file),
    }));
    const extra = openDiskPaths
      .filter((p) => !changeByFile.has(p))
      .map((p) => ({ key: `d:${p}`, path: p, ...where(p) }));
    return [...fromChanges, ...extra];
  }, [changes, openDiskPaths, changeByFile, multi, rootsKey, primary]); // eslint-disable-line react-hooks/exhaustive-deps -- roots 由 rootsKey 决定

  /** 本会话改动文件的 Diff 标签（和文件标签同一排；同一文件的文件标签是另一个） */
  const diffTabOf = useCallback(
    (f: ReviewFile) => ({
      key: `session\u0000${cwd ?? ''}\u0000${f.path}`,
      path: f.path,
      file: f,
      cwd,
      onSaved: () => setNonce((n) => n + 1),
      onRefresh: () => setNonce((n) => n + 1),
    }),
    [cwd],
  );
  const openDiff = resource?.openDiff;
  const updateDiff = resource?.updateDiff;
  /** 在预览区打开（或切到）这个改动文件的 Diff 标签；预览区不可用时返回 false */
  const openChangeDiff = (file: string, entry?: ChangeEntry): boolean => {
    if (!openDiff) return false;
    const f =
      previewFiles.find((x) => x.key === `c:${file}`) ??
      (entry ? { key: `c:${file}`, path: file, change: entry } : undefined);
    if (!f) return false;
    openDiff(diffTabOf(f));
    return true;
  };
  // 本会话改动更新后，已经开着的 Diff 标签换成最新的
  useEffect(() => {
    if (!updateDiff) return;
    for (const f of previewFiles) if (f.change) updateDiff(diffTabOf(f));
  }, [previewFiles, diffTabOf, updateDiff]);

  /** 摘要卡「查看变更」→ 预览区打开那个文件的 Diff 标签 + 右栏高亮文件 */
  useEffect(() => {
    if (!workbench) return;
    setView('changes');
    setFilter('');
    const file = workbench.file ?? workbench.entries?.[0]?.file ?? changes[0]?.file ?? null;
    if (file) {
      setSelectedFile(file);
      setPreviewKey(`c:${file}`);
      const entry = workbench.entries?.find((e) => e.file === file) ?? changeByFile.get(file);
      // 已在预览区开了 Diff 标签：不再在对话旁另开一栏
      if (openChangeDiff(file, entry)) closeWorkbench();
    }
    panelRef.current?.focus({ preventScroll: true });
  }, [workbench]); // eslint-disable-line react-hooks/exhaustive-deps -- focus on open only

  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      if (
        !panelRef.current?.contains(document.activeElement) &&
        document.activeElement !== panelRef.current
      ) {
        if (!previewKey && !workbench) return;
      }
      if (e.key === 'Escape') {
        // 聊天输入框等面板外的输入控件里按 Esc 不关预览 / 中栏 Diff；预览里的编辑框仍算自己人
        if (
          shouldIgnoreEscape(
            e,
            (tg) =>
              !!panelRef.current?.contains(tg as Node) ||
              !!(tg as Element | null)?.closest?.('[data-testid="file-preview"]'),
          )
        )
          return;
        if (previewKey) {
          e.preventDefault();
          setPreviewKey(null);
          closeWorkbench();
        } else if (workbench) {
          closeWorkbench();
        }
      }
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [previewKey, workbench, closeWorkbench]);

  if (!lockedView && !changes.length && !cwd) return null;

  const gitNote = (() => {
    if (source === 'git') return null;
    const bad = fds.map((r) => reports[r]).find((x) => x?.state === 'error');
    return bad ? bad.error || t('ui.session-workspace.could-not-read-git-status') : null;
  })();

  const pickFile = (file: string) => {
    setSelectedFile(file);
    if (view === 'workspace') {
      setPreviewKey(null);
      closeWorkbench();
      const root = rootOf(roots, file) ?? cwd;
      if (root && resource)
        resource.open(workspaceFileHref(root, file), { ...resource.scope, cwd: root });
      return;
    }
    const c = changeByFile.get(file);
    if (c && openChangeDiff(file, c)) {
      // 改动文件：预览区打开它的 Diff 标签（和文件标签同一排）
      setPreviewKey(`c:${file}`);
      closeWorkbench();
    } else if (c) {
      setPreviewKey(`c:${file}`);
      openWorkbench({
        file,
        messageId: c.messageId,
        entries: changes,
        sourceLabel: t('ui.session-workspace.last-turn'),
      });
    } else {
      // 没改过的文件：在中栏看内容（与本会话 Diff 互斥）
      setPreviewKey(null);
      closeWorkbench();
      const root = rootOf(roots, file) ?? cwd;
      if (root && resource)
        resource.open(workspaceFileHref(root, file), { ...resource.scope, cwd: root });
    }
  };

  const openFullscreen = () =>
    openDetail({
      entries: changes,
      file: selectedFile ?? changes[0]?.file,
      sourceLabel: t('ui.providers-schedule.all'),
      messageId: changes[0]?.messageId,
    });

  // 中栏预览只在同一来源（磁盘 d: / 本会话 c:）的文件间前后切换
  const portalFiles = previewKey
    ? previewFiles.filter((f) => f.key[0] === previewKey[0])
    : previewFiles;
  const changesActive = view === 'changes';
  const workspaceActive = view === 'workspace';
  const changesCount = source === 'git' ? gitTotals.files : changes.length;
  const openWorkspace = () => {
    setView('workspace');
    void refreshDisk();
  };
  const refreshing = workspaceActive ? diskBusy : source === 'loading';
  const diskEmpty = !Object.values(diskTrees).some((l) => l.length);
  // 只有真有内容可筛时才显示筛选框
  const showFilter = changesActive
    ? source === 'git'
      ? gitTotals.files > 0
      : changes.length > 0
    : !diskErr && (!diskEmpty || changes.length > 0);

  const showWorkspaceRefresh = workspaceActive && !!cwd;
  const filterBox =
    showFilter || showWorkspaceRefresh ? (
      <div className={pane.toolRow}>
        {showFilter ? (
          <label className={styles.wbFilter}>
            <Search size={12} />
            <input
              value={filter}
              onChange={(e) => setFilter(e.target.value)}
              placeholder={t('ui.session-workspace.filter-files')}
              aria-label={t('ui.session-workspace.filter-files')}
              data-testid="files-rail-filter"
            />
          </label>
        ) : (
          <span className={styles.wbSpacer} />
        )}
        {showWorkspaceRefresh ? (
          <button
            type="button"
            className={styles.iconBtn}
            onClick={() => {
              setNonce((n) => n + 1);
              void refreshDisk();
            }}
            disabled={refreshing}
            aria-label={t('ui.knowledge-local.refresh')}
            data-testid="files-rail-refresh"
          >
            <RefreshCw size={14} className={refreshing ? styles.spin : undefined} />
          </button>
        ) : null}
        {changesActive && source === 'git' && gitTotals.sessionInGit > 0 ? (
          <button
            type="button"
            className={pane.chip}
            aria-pressed={onlySession}
            data-active={onlySession || undefined}
            data-testid="changes-only-session"
            onClick={() => setOnlySession((v) => !v)}
          >
            <Bot size={12} />
            {t('ui.slash-commands.this-session')}
            <span className={styles.count}>{gitTotals.sessionInGit}</span>
          </button>
        ) : null}
      </div>
    ) : null;

  const sessionTree = (
    <div className={styles.railTree} data-testid="files-rail-tree">
      <ChangeFileTree
        nodes={changesActive ? changedTree : workspaceTree}
        active={selectedFile}
        onPick={pickFile}
        filter={treeFilter}
        testIdPrefix="rail"
        baseCwd={primary ?? cwd}
        defaultOpen={changesActive}
        messageIdByFile={Object.fromEntries(changes.map((c) => [c.file, c.messageId]))}
        onLocate={(_file, messageId) => {
          if (messageId) locateChangeMessage(messageId);
        }}
      />
    </div>
  );

  // 各仓库段一直挂着（报状态、跟着助手的改动刷新）；不在「改动」视图或不是 git 时不画
  // segmenting：一个目录里放了多个项目，按文件夹 + 子仓库分段；只有一个文件夹时就是整个「改动」视图，没有段头
  const segmenting = fds.length > 1;
  const visibleKeys = new Set(fds.map((r) => workspaceKey(r)));
  /** 轮到读 git 的那一段：前面的段都读到了才轮到后面（它们读到了这里才知道有没有改动、显不显示） */
  const pendingAt = mounted.findIndex((r) => !reports[r] || reports[r]?.state === 'loading');
  const q = filter.trim().toLowerCase();
  const sections = mounted.map((r, i) => (
    <RepoGitSection
      key={r}
      cwd={r}
      keyPrefix={segmenting ? `g:${i}|` : 'g:'}
      label={segmenting && visibleKeys.has(workspaceKey(r)) ? sectionLabel(r) : undefined}
      primary={segmenting && r === roots[0] && visibleKeys.has(workspaceKey(r))}
      collapsed={segmenting ? !!collapsed[workspaceKey(r)] : false}
      onToggle={() => setCollapsed((m) => ({ ...m, [workspaceKey(r)]: !m[workspaceKey(r)] }))}
      firstPending={pendingAt >= 0 && i > pendingAt}
      hideNestedDirs={segmenting ? subsOf(r) : undefined}
      show={
        lockedView === 'workspace'
          ? 'none'
          : dupOf(r) || !visibleKeys.has(workspaceKey(r))
            ? 'none'
            : changesActive
              ? 'all'
              : segmenting
                ? 'none'
                : 'branch'
      }
      busy={busy}
      changes={multi ? (changesByRoot.get(r) ?? []) : changes}
      query={q}
      onlySession={onlySession}
      setOnlySession={setOnlySession}
      previewKey={previewKey}
      setPreviewKey={setPreviewKey}
      selectedFile={selectedFile}
      setSelectedFile={setSelectedFile}
      nonce={nonce}
      onReport={onReport}
    />
  ));

  return (
    <section
      ref={panelRef}
      className={styles.panel}
      data-testid="session-changes-panel"
      data-rail={rail || undefined}
      data-focused={workbench ? 'true' : undefined}
      data-layout="tree"
      data-view={view}
      data-source={changesActive ? source : undefined}
      data-multi={multi || undefined}
      tabIndex={-1}
    >
      {/* 一行：左侧「改动 · 文件」分段，右侧统计与操作；与 ChatHeader 同高 */}
      {(lockedView !== 'workspace' || onClose) && (
        <header className={styles.panelHead}>
          {!lockedView && (
            <div
              ref={viewSegRef}
              data-sliding={viewSegIndicator.visible ? 'true' : undefined}
              className={pane.seg}
              role="tablist"
              aria-label={t('ui.session-workspace.changes-panel-view')}
            >
              {viewSegIndicator.visible && (
                <span
                  aria-hidden="true"
                  data-animate={viewSegIndicator.animate ? 'true' : undefined}
                  className={pane.segIndicator}
                  style={{
                    width: `${viewSegIndicator.width}px`,
                    height: `${viewSegIndicator.height}px`,
                    transform: `translate3d(${viewSegIndicator.left}px, ${viewSegIndicator.top}px, 0)`,
                  }}
                />
              )}
              <button
                type="button"
                role="tab"
                aria-selected={changesActive}
                className={pane.segBtn}
                data-active={changesActive || undefined}
                data-testid="rail-tab-changes"
                onClick={() => setView('changes')}
              >
                {t('ui.session-workspace.changes')}
                {changesCount ? (
                  <span className={styles.count} data-pulse={badgePulse || undefined}>
                    {changesCount}
                  </span>
                ) : null}
              </button>
              <button
                type="button"
                role="tab"
                aria-selected={workspaceActive}
                className={pane.segBtn}
                data-active={workspaceActive || undefined}
                data-testid="rail-tab-workspace"
                onClick={openWorkspace}
              >
                {t('ui.knowledge-local.files')}
              </button>
            </div>
          )}
          <span className={styles.wbSpacer} />
          {summary.files > 0 && changesActive ? (
            <span
              className={`${styles.summary} ${pane.railSummary}`}
              data-pulse={badgePulse || undefined}
              data-testid="changes-summary"
            >
              <span className={styles.add}>+{summary.added}</span>{' '}
              <span className={styles.del}>−{summary.removed}</span>
            </span>
          ) : null}
          {cwd && !workspaceActive ? (
            <button
              type="button"
              className={styles.iconBtn}
              onClick={() => {
                setNonce((n) => n + 1);
                setNestedScan((n) => n + 1);
                if (workspaceActive) void refreshDisk();
              }}
              disabled={refreshing}
              aria-label={t('ui.knowledge-local.refresh')}
              data-testid={workspaceActive ? 'files-rail-refresh' : 'git-refresh'}
            >
              <RefreshCw size={14} className={refreshing ? styles.spin : undefined} />
            </button>
          ) : null}
          {rail && changes.length > 0 ? (
            <button
              type="button"
              className={styles.iconBtn}
              data-testid="rail-open-fullscreen"
              aria-label={t('ui.session-workspace.full-screen-review')}
              onClick={openFullscreen}
            >
              <Expand size={14} />
            </button>
          ) : null}
          {onClose ? (
            <button
              type="button"
              className={styles.iconBtn}
              aria-label={t('ui.session-workspace.hide-changes-panel')}
              data-testid="files-rail-close"
              onClick={onClose}
            >
              <PanelRightClose size={14} />
            </button>
          ) : null}
        </header>
      )}

      {/* 各仓库段一直挂在同一个位置（换视图 / 数据源时不重新挂载）；不在「改动 · git」时不画，但仍报状态 */}
      {changesActive && source === 'git' ? filterBox : null}
      {lockedView === 'workspace' ? null : (
        <div
          className={
            segmenting && changesActive && source === 'git' ? pane.repoStack : pane.repoSingle
          }
          data-testid={segmenting ? 'repo-stack' : undefined}
        >
          {sections}
        </div>
      )}
      {changesActive && source === 'git' ? null : (
        <>
          {changesActive ? (
            <div className={styles.railBody} data-testid="changes-list" data-layout="tree">
              <div
                className={styles.railTreePane}
                data-testid="rail-tree-pane"
                style={{ flex: '1 1 auto', minWidth: 0, borderLeft: 'none' }}
              >
                {source === 'loading' ? (
                  <p className={styles.empty}>{t('ui.session-workspace.reading-git')}</p>
                ) : (
                  <>
                    {gitNote ? (
                      <p className={styles.hint} data-testid="git-friendly-error">
                        {gitNote}
                      </p>
                    ) : null}
                    {filterBox}
                    {!changes.length ? (
                      <div className={pane.empty} data-testid="files-rail-no-changes">
                        <p>{t('ui.session-workspace.no-file-changes-in-this-session-yet')}</p>
                        {cwd && !lockedView ? (
                          <div className={pane.emptyActions}>
                            <button type="button" className={pane.link} onClick={openWorkspace}>
                              <FolderTree size={12} />
                              {t('ui.session-workspace.browse-workspace-files')}
                            </button>
                          </div>
                        ) : null}
                      </div>
                    ) : (
                      sessionTree
                    )}
                  </>
                )}
              </div>
            </div>
          ) : (
            <div className={styles.railBody} data-testid="changes-list" data-layout="tree">
              <div
                className={styles.railTreePane}
                data-testid="rail-tree-pane"
                style={{ flex: '1 1 auto', minWidth: 0, borderLeft: 'none' }}
              >
                {filterBox}
                {diskErr ? (
                  <p className={styles.empty} data-testid="files-rail-disk-error">
                    {diskErr}
                  </p>
                ) : diskEmpty && !changes.length && !diskBusy && !multi ? (
                  <p className={styles.empty}>
                    {cwd
                      ? t('ui.session-workspace.workspace-is-empty')
                      : t('ui.session-workspace.this-session-has-no-working-directory')}
                  </p>
                ) : (
                  sessionTree
                )}
              </div>
            </div>
          )}
        </>
      )}
      {previewing && !previewKey!.startsWith('g:') && previewSlot && portalFiles.length > 0
        ? createPortal(
            <FileReview
              hideFileTabs
              files={portalFiles}
              activeKey={previewKey!}
              cwd={cwd}
              onActiveKey={setPreviewKey}
              onClose={() => setPreviewKey(null)}
              onSaved={() => setNonce((n) => n + 1)}
              onRefresh={() => setNonce((n) => n + 1)}
            />,
            previewSlot,
          )
        : null}
    </section>
  );
};
