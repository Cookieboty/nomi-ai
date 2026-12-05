/**
 * 右栏「改动」里的一个 git 仓库：分支 · 同步、worktree 切换、已暂存 / 未暂存列表、提交框，以及它的文件在中栏的预览。
 * 项目有多个文件夹时每个仓库一段（同一个仓库的多个文件夹按 gitRoot 合成一段，由右栏决定隐藏哪段）；
 * 只有一个文件夹时就是整个「改动」视图，没有段头。
 * 不是 git 仓库 / 读不到时不画，只把状态报给右栏（全都不是 git 仓库时右栏退回本会话变更树）。
 */
import { Select, t } from '@nomi-ai/ui';
import {
  IconRobot as Bot,
  IconChevronDown as ChevronDown,
  IconChevronRight as ChevronRight,
  IconFolderCode as FolderGit2,
  IconCurrentLocation as LocateFixed,
  IconMinus as Minus,
  IconPlus as Plus,
  IconArrowBackUp as Undo2,
} from '@tabler/icons-react';
import React, { useCallback, useEffect, useMemo, useRef, useState } from 'react';
import { createPortal } from 'react-dom';

import { useResourceContext } from '../../contexts/ResourceContext';
import { useGitBranch } from '../../hooks/useGitBranch';
import { useGitSync, useGitWorktrees } from '../../hooks/useGitSync';
import { harnessClient, type GitDiffResult } from '../../services/harnessClient';
import { buildCommitPrompt } from '../../utils/commitPrompt';
import { clearFilePathDrag, resolveDragPath, startFilePathDrag } from '../../utils/filePathDrag';
import { onWindowFocus } from '../../utils/focusRefresh';
import {
  isNotGitRepoError,
  parseGitStatus,
  splitUnifiedDiff,
  type GitFileEntry,
  type ParsedDiffFile,
} from '../../utils/gitStatusParse';
import { parsePatch } from '../../utils/lineDiff';
import { locateChangeMessage, type ChangeEntry } from '../../utils/sessionChanges';
import type { FileDiff as ToolFileDiff } from '../../utils/toolTrace';
import { workspaceRelPath } from '../../utils/workspacePath';
import { editsElsewhere, samePath, worktreeLabel } from '../../utils/worktrees';
import { BranchPicker } from '../BranchPicker';

import { useChangesUi } from './ChangesUiContext';
import { FileReview, type ReviewFile } from './FileReview';
import { GitCommitBox, GitSyncButtons, useGitOps } from './GitCommitBox';
import styles from './SessionWorkspace.module.css';
import pane from './WorkspacePane.module.css';

/** 自动触发的 git diff 刷新合并窗口 */
const GIT_REFRESH_DEBOUNCE_MS = 300;

export const relOf = (cwd: string | null | undefined, file: string) =>
  workspaceRelPath(cwd, file).replace(/\\/g, '/').replace(/^\.\//, '');

type GitArea = 'staged' | 'unstaged';

/** 一个文件在某个区（已暂存 / 未暂存）里的一行；部分暂存的文件两区各一行 */
interface GitItem {
  entry: GitFileEntry;
  area: GitArea;
  letter: GitFileEntry['letter'];
  diff?: ParsedDiffFile;
  /** 增删行数：numstat 优先（diff 文本过大被截断时也完整），没有时取解析出的 diff */
  added?: number;
  removed?: number;
  key: string;
}

/** 一段报给右栏的状态：右栏据此决定数据源、合计与哪段重复 */
export interface RepoReport {
  state: 'loading' | 'git' | 'not-git' | 'error';
  error?: string;
  gitRoot?: string;
  files: number;
  added: number;
  removed: number;
  /** 本会话助手改过、且在这个仓库的未提交改动里的文件数 */
  sessionInGit: number;
  /** 这个仓库 git status 里的路径（相对仓库根）。右栏用来判断父目录的改动是不是只有嵌套仓库目录 */
  paths: string[];
}

const GitRow: React.FC<{
  entry: GitFileEntry;
  letter: GitFileEntry['letter'];
  area: GitArea;
  added?: number;
  removed?: number;
  dragPath?: string | null;
  /** 本会话助手改过这个文件 */
  session?: ChangeEntry;
  selected: boolean;
  onSelect: () => void;
  /** 暂存（未暂存区）/ 取消暂存（已暂存区）；没有时不显示按钮 */
  onStage?: () => void;
  stageDisabled?: boolean;
  /** 放弃未暂存的改动（只在未暂存区） */
  onDiscard?: () => void;
}> = ({
  entry,
  letter,
  area,
  added,
  removed,
  dragPath,
  session,
  selected,
  onSelect,
  onStage,
  stageDisabled,
  onDiscard,
}) => (
  <div
    className={`${styles.row} ${pane.gitRow}`}
    data-testid="git-row"
    data-area={area}
    data-selected={selected || undefined}
    data-session={session ? true : undefined}
    data-file={entry.path}
  >
    <button
      type="button"
      className={styles.rowHead}
      draggable={!!dragPath}
      onDragStart={(e) => {
        if (!dragPath) return;
        startFilePathDrag(e.dataTransfer, { path: dragPath, kind: 'file' });
      }}
      onDragEnd={() => clearFilePathDrag()}
      onClick={onSelect}
    >
      <span className={styles.letter} data-letter={letter} title={`${entry.index}${entry.work}`}>
        {letter}
      </span>
      <span className={pane.gitName} title={entry.path}>
        {entry.path.split('/').pop()}
      </span>
      <span className={pane.gitDir} aria-hidden>
        {entry.path.includes('/') ? entry.path.slice(0, entry.path.lastIndexOf('/')) : ''}
      </span>
      <span className={pane.gitMeta}>
        {session ? (
          <span
            className={pane.sessionMark}
            aria-label={t('ui.session-workspace.edited-by-the-assistant-in-this-session')}
            data-testid="git-row-session"
          >
            <Bot size={12} />
          </span>
        ) : null}
        {entry.untracked ? (
          <span className={styles.badge}>{t('ui.session-workspace.untracked')}</span>
        ) : null}
        {(added != null || removed != null) && (
          <span className={styles.stat}>
            {added != null ? <span className={styles.add}>+{added}</span> : null}
            {removed != null ? <span className={styles.del}>−{removed}</span> : null}
          </span>
        )}
      </span>
    </button>
    <span className={pane.gitActions}>
      {session?.messageId ? (
        <button
          type="button"
          className={styles.iconBtn}
          data-testid="change-locate"
          aria-label={t('ui.session-workspace.show-in-conversation')}
          onClick={() => locateChangeMessage(session.messageId)}
        >
          <LocateFixed size={12} />
        </button>
      ) : null}
      {onDiscard ? (
        <button
          type="button"
          className={styles.iconBtn}
          data-testid="git-row-discard"
          disabled={stageDisabled}
          aria-label={`${t('ui.session-workspace.discard-changes')} ${entry.path}`}
          onClick={onDiscard}
        >
          <Undo2 size={12} />
        </button>
      ) : null}
      {onStage ? (
        <button
          type="button"
          className={styles.iconBtn}
          data-testid={area === 'staged' ? 'git-row-unstage' : 'git-row-stage'}
          disabled={stageDisabled}
          aria-label={`${
            area === 'staged' ? t('ui.session-workspace.unstage') : t('ui.session-workspace.stage')
          } ${entry.path}`}
          onClick={onStage}
        >
          {area === 'staged' ? <Minus size={12} /> : <Plus size={12} />}
        </button>
      ) : null}
    </span>
  </div>
);

/** 取消暂存时改名的旧路径也要一起，否则旧路径的删除还留在暂存区 */
const stagePaths = (rows: readonly GitItem[], area: GitArea) => [
  ...new Set(
    rows.flatMap((r) =>
      area === 'staged' && r.entry.from ? [r.entry.path, r.entry.from] : [r.entry.path],
    ),
  ),
];

export const RepoGitSection: React.FC<{
  /** 这一段对应的项目文件夹 */
  cwd: string;
  /** 预览 key 的前缀（单个文件夹时 'g:'，多个时每段不同） */
  keyPrefix: string;
  /** 多个文件夹时的段头：文件夹名；不给 = 只有一个文件夹，没有段头 */
  label?: string;
  /** 主文件夹（段头带星标） */
  primary?: boolean;
  /** 段已收起（由右栏持有，默认展开）：只留段头一行 */
  collapsed?: boolean;
  onToggle?: () => void;
  /** 这一段在右栏的位置：排在前面的段还没读到 git 时先不读（几十个子仓库不一起打满），读到后右栏把它放出来再读 */
  firstPending?: boolean;
  /** all：整段；branch：只画分支栏（只有一个文件夹、在看「文件」时）；none：不画（仍挂着报告状态） */
  show: 'all' | 'branch' | 'none';
  /** 当前标签正在跑：跑完后自动刷新 git 状态 */
  busy: boolean;
  /** 本会话助手改过的文件（全部，按路径对到这个仓库） */
  changes: readonly ChangeEntry[];
  /** 筛选（已转小写）与「只看本会话」 */
  query: string;
  onlySession: boolean;
  setOnlySession: (v: boolean) => void;
  previewKey: string | null;
  setPreviewKey: (k: string | null) => void;
  selectedFile: string | null;
  setSelectedFile: (f: string | null) => void;
  /** 右栏标题的「刷新」：每次加一就重读 git 与分支 */
  nonce: number;
  /** 父目录这一段里不要列出的嵌套仓库目录（绝对路径）。报告仍用完整 status */
  hideNestedDirs?: readonly string[];
  onReport: (cwd: string, r: RepoReport) => void;
}> = ({
  cwd,
  keyPrefix,
  label,
  primary,
  collapsed: collapsedProp,
  onToggle,
  firstPending,
  show,
  busy,
  changes,
  query: q,
  onlySession,
  setOnlySession,
  previewKey,
  setPreviewKey,
  selectedFile,
  setSelectedFile,
  nonce,
  hideNestedDirs,
  onReport,
}) => {
  const { closeWorkbench, previewSlot, fillComposer } = useChangesUi();
  const resource = useResourceContext();
  const [git, setGit] = useState<GitDiffResult | null>(null);
  /** 段头收起：由右栏持有；段头「收起的仓库还开着」时至少读一次（合段前主文件夹的那段） */
  const [collapsedOwn, setCollapsedOwn] = useState(false);
  const collapsed = collapsedProp ?? collapsedOwn;
  const setCollapsed = onToggle ?? ((updater: (v: boolean) => boolean) => setCollapsedOwn(updater));
  /** 手动刷新 / 切分支后连同分支一起重读 */
  const [branchNonce, setBranchNonce] = useState(0);
  /** 切到同一仓库的另一个 worktree 看改动（null = 这个文件夹自己）；换文件夹时回到它 */
  const [wtCwd, setWtCwd] = useState<string | null>(null);
  const [wtFor, setWtFor] = useState(cwd);
  if (wtFor !== cwd) {
    setWtFor(cwd);
    setWtCwd(null);
  }
  /** 改动 / 提交 / 同步针对的目录 */
  const gitCwd = wtCwd ?? cwd;
  const worktreeList = useGitWorktrees(cwd, busy, branchNonce + nonce);
  const worktrees = useMemo(() => worktreeList?.worktrees ?? [], [worktreeList]);
  const branch = useGitBranch(gitCwd, busy, branchNonce + nonce);
  const sync = useGitSync(gitCwd, busy, branchNonce + nonce);

  /** git 给的是相对仓库的路径，工具调用里多是绝对路径：统一换成相对路径再对 */
  const changeByRel = useMemo(
    () => new Map(changes.map((c) => [relOf(gitCwd, c.file), c])),
    [changes, gitCwd],
  );

  // 只认最后一次请求的结果（换目录时旧请求晚到不覆盖）
  const gitReq = useRef(0);
  /** 不画出来的段也照常刷新（躲在后面的段报状态，右栏才看得到有改动的仓库）；只有完全不在「改动」视图时才停 */
  const hiddenInView = show === 'none';
  /** 换目录时先报「在读」（右栏据此放行后面的段） */
  const refreshGit = useCallback(async () => {
    const id = ++gitReq.current;
    setGit(null);
    let next: GitDiffResult;
    try {
      next = await harnessClient.gitDiff(gitCwd);
    } catch (e) {
      next = {
        ok: false,
        status: '',
        stat: '',
        diff: '',
        truncated: false,
        error: e instanceof Error ? e.message : String(e),
      };
    }
    if (id !== gitReq.current) return;
    setGit(next);
  }, [gitCwd]);
  const refreshAll = useCallback(() => {
    setBranchNonce((n) => n + 1);
    void refreshGit();
  }, [refreshGit]);
  const ops = useGitOps(gitCwd, refreshAll);

  // 收起后段里的 Diff 标签不再更新（预览区里仍是最后一次的画面）
  // 换目录：立即刷新。助手又改了文件、一轮跑完、窗口重新拿到焦点：常在同一刻接连发生，合并成一次 git diff
  useEffect(() => setGit(null), [gitCwd]);
  useEffect(() => {
    if (firstPending) return;
    void refreshGit();
  }, [refreshGit, nonce, firstPending]);
  const gitTimer = useRef(0);
  const scheduleGit = useCallback(() => {
    if (hiddenInView) return;
    window.clearTimeout(gitTimer.current);
    gitTimer.current = window.setTimeout(() => void refreshGit(), GIT_REFRESH_DEBOUNCE_MS);
  }, [refreshGit, hiddenInView]);
  useEffect(() => () => window.clearTimeout(gitTimer.current), []);
  const prevChangeCount = useRef(changes.length);
  useEffect(() => {
    if (prevChangeCount.current === changes.length) return;
    prevChangeCount.current = changes.length;
    scheduleGit();
  }, [changes.length, scheduleGit]);
  const wasBusy = useRef(busy);
  useEffect(() => {
    if (wasBusy.current && !busy) scheduleGit();
    wasBusy.current = busy;
  }, [busy, scheduleGit]);
  // 切回窗口：至多每 5 秒重读一次
  useEffect(() => onWindowFocus(scheduleGit), [scheduleGit]);

  const gitFiles = useMemo(() => parseGitStatus(git?.status ?? ''), [git?.status]);
  const shownGitFiles = useMemo(() => {
    if (!hideNestedDirs?.length) return gitFiles;
    const hidden = new Set(
      hideNestedDirs.map((d) => relOf(cwd, d).replace(/\\/g, '/').replace(/\/+$/, '')),
    );
    return gitFiles.filter((g) => {
      const rel = g.path.replace(/\\/g, '/').replace(/\/+$/, '');
      if (hidden.has(rel)) return false;
      for (const h of hidden) if (h && rel.startsWith(`${h}/`)) return false;
      return true;
    });
  }, [gitFiles, hideNestedDirs, cwd]);
  const gitDiffs = useMemo(() => splitUnifiedDiff(git?.diff ?? ''), [git?.diff]);
  /** 每个区各自的 diff；老版本主进程没有分开给时退回相对 HEAD 的整份 */
  const gitItems = useMemo(() => {
    const byPath = (raw: string | undefined) => {
      const m = new Map<string, ParsedDiffFile>();
      for (const d of raw == null ? gitDiffs : splitUnifiedDiff(raw)) m.set(d.file, d);
      return m;
    };
    const staged = byPath(git?.staged);
    const unstaged = byPath(git?.unstaged);
    const ns = git?.numstat;
    const counts = (n: { added: number; removed: number } | undefined, d?: ParsedDiffFile) =>
      n ? { added: n.added, removed: n.removed } : { added: d?.added, removed: d?.removed };
    const out: GitItem[] = [];
    for (const g of shownGitFiles) {
      if (g.staged) {
        const diff = staged.get(g.path);
        out.push({
          entry: g,
          area: 'staged',
          letter: g.index,
          diff,
          ...counts(ns?.staged[g.path], diff),
          key: `${keyPrefix}s:${g.path}`,
        });
      }
      if (g.unstaged) {
        const letter = g.untracked ? '?' : g.work;
        const diff = unstaged.get(g.path);
        out.push({
          entry: g,
          area: 'unstaged',
          letter,
          diff,
          ...counts(ns?.unstaged[g.path], diff),
          key: `${keyPrefix}u:${g.path}`,
        });
      }
    }
    return out;
  }, [shownGitFiles, gitDiffs, git?.staged, git?.unstaged, git?.numstat, keyPrefix]);
  const sessionInGit = useMemo(
    () => gitFiles.filter((g) => changeByRel.has(g.path)).length,
    [gitFiles, changeByRel],
  );
  const gitRows = useMemo(
    () =>
      gitItems.filter(
        ({ entry: g }) =>
          (!onlySession || changeByRel.has(g.path)) && (!q || g.path.toLowerCase().includes(q)),
      ),
    [gitItems, onlySession, changeByRel, q],
  );
  const stagedRows = gitRows.filter((r) => r.area === 'staged');
  const unstagedRows = gitRows.filter((r) => r.area === 'unstaged');

  // 报给右栏：数据源、合计（numstat 不受 diff 文本上限影响）、仓库根
  const report = useMemo<RepoReport>(() => {
    if (!git) return { state: 'loading', files: 0, added: 0, removed: 0, sessionInGit: 0, paths: [] };
    if (!git.ok)
      return {
        state: isNotGitRepoError(git.error) ? 'not-git' : 'error',
        error: git.error,
        files: 0,
        added: 0,
        removed: 0,
        sessionInGit: 0,
        paths: [],
      };
    let added = 0;
    let removed = 0;
    for (const d of git.numstat ? Object.values(git.numstat.head) : gitDiffs) {
      added += d.added;
      removed += d.removed;
    }
    return {
      state: 'git',
      gitRoot: git.gitRoot,
      files: gitFiles.length,
      added,
      removed,
      sessionInGit,
      paths: gitFiles.map((g) => g.path),
    };
  }, [git, gitDiffs, gitFiles, sessionInGit]);

  const previewFiles: ReviewFile[] = useMemo(
    () =>
      gitItems.map(({ entry: g, letter, diff: d, added, removed, key }) => {
        const gitDiff: ToolFileDiff | undefined = d
          ? { file: d.file, diff: parsePatch(d.body) }
          : undefined;
        return { key, path: g.path, letter, added, removed, gitDiff };
      }),
    [gitItems],
  );
  /** 文件 Diff 标签（暂存 / 未暂存各一个；同一文件的文件标签是另一个） */
  const diffTabOf = useCallback(
    (f: ReviewFile) => ({
      key: `git\u0000${gitCwd}\u0000${f.key}`,
      path: f.path,
      file: f,
      cwd: gitCwd,
      onSaved: () => void refreshGit(),
      onRefresh: () => refreshGit(),
    }),
    [gitCwd, refreshGit],
  );
  // git 刷新后，已经开着的 Diff 标签换成最新的改动（包括改动消失时清空旧 diff）
  const updateDiff = resource?.updateDiff;
  const syncDiffs = resource?.syncDiffs;
  const gitOk = !!git?.ok;
  // 右栏要先知道别的段读到了有改动的仓库（才切成按 git 显示、挂着隐藏的段报状态），
  // 所以这一段的 git 一读到就先报，不必等下面的 Diff 标签同步
  useEffect(() => onReport(cwd, report), [cwd, report, onReport]);
  useEffect(() => {
    // 不画出来的段（还没轮到 / 收起时别的视图中）不碰预览区的标签
    if (!gitOk || show === 'none') return;
    if (syncDiffs) {
      syncDiffs(`git\u0000${gitCwd}\u0000${keyPrefix}`, previewFiles.map(diffTabOf));
      return;
    }
    if (!updateDiff) return;
    for (const f of previewFiles) updateDiff(diffTabOf(f));
  }, [gitOk, show, gitCwd, keyPrefix, previewFiles, diffTabOf, syncDiffs, updateDiff]);

  if (report.state !== 'git' || show === 'none') return null;
  const headOnly = show !== 'all' || collapsed;

  const mine = !!previewKey?.startsWith(keyPrefix);

  /** 「提交」与「让助手提交」针对的文件：有过滤 / 只看本会话时是过滤后的 */
  const pickedRows = onlySession || q ? gitRows : gitItems;
  const stagedCount = shownGitFiles.filter((g) => g.staged).length;
  const commitPaths = [...new Set(pickedRows.map((r) => r.entry.path))];

  /** 交给当前助手提交：只填进输入框，用户看过再发。多个仓库时写明在哪个仓库 */
  const askCommit = () => {
    const paths = new Set(commitPaths);
    const files = shownGitFiles
      .filter((g) => paths.has(g.path))
      .map((g) => ({ path: g.path, staged: g.staged, unstaged: g.unstaged }));
    if (files.length) fillComposer(buildCommitPrompt(files, wtCwd ?? (label ? gitCwd : undefined)));
  };

  // worktree：正在看的那个（文件夹所在的，或切过去的）；助手改的文件落在别的 worktree 时提示
  const liveWorktrees = worktrees.filter((w) => !w.prunable);
  const viewing =
    (wtCwd
      ? liveWorktrees.find((w) => samePath(w.path, wtCwd))
      : liveWorktrees.find((w) => w.current)) ?? null;
  const elsewhere = viewing
    ? editsElsewhere(
        changes.map((c) => c.file),
        liveWorktrees,
        viewing.path,
      ).sort((a, b) => b.count - a.count)[0]
    : undefined;
  const pickWorktree = (p: string) => {
    const home = liveWorktrees.find((w) => w.current);
    setWtCwd(home && samePath(home.path, p) ? null : p);
    setPreviewKey(null);
    setSelectedFile(null);
    setOnlySession(false);
  };
  /** 点改动文件：在预览区打开（或切到）它的 Diff 标签，和文件标签同一排 */
  const pickGit = (item: GitItem) => {
    setSelectedFile(item.entry.path);
    closeWorkbench();
    const f = previewFiles.find((x) => x.key === item.key);
    if (f && resource?.openDiff) {
      setPreviewKey(null);
      resource.openDiff(diffTabOf(f));
    } else {
      setPreviewKey(item.key);
    }
  };
  const selectedRel = selectedFile ? relOf(gitCwd, selectedFile) : null;

  const head = label ? (
    <button
      type="button"
      className={pane.repoHead}
      aria-expanded={!collapsed}
      data-testid="repo-section-toggle"
      onClick={() => setCollapsed((v) => !v)}
    >
      {collapsed ? <ChevronRight size={12} /> : <ChevronDown size={12} />}
      <FolderGit2 size={13} aria-hidden />
      <span className={pane.repoName}>{label}</span>
      {primary ? (
        <span className={pane.repoPrimary}>{t('ui.cli-monitor.project-primary')}</span>
      ) : null}
      <span className={styles.wbSpacer} />
      {collapsed && branch ? (
        <span className={pane.repoMeta} data-testid="repo-section-branch">
          {branch}
        </span>
      ) : null}
      {collapsed && !shownGitFiles.length ? (
        <span className={pane.repoMeta} data-testid="repo-section-clean">
          {t('ui.session-workspace.working-tree-clean-nothing-to-commit')}
        </span>
      ) : null}
      {shownGitFiles.length ? <span className={styles.count}>{shownGitFiles.length}</span> : null}
    </button>
  ) : null;

  const branchBar = branch ? (
    <div
      className={styles.branchBar}
      title={t('ui.session-workspace.current-branch', branch)}
      data-testid="rail-git-branch"
    >
      {/* 点开切换 / 新建分支；助手正在跑时不让切（它可能正在改这个仓库） */}
      <BranchPicker
        cwd={gitCwd}
        branch={branch}
        disabled={busy}
        className={styles.branchPicker}
        testId="rail-branch-picker"
        onSwitched={() => setBranchNonce((n) => n + 1)}
      />
      <GitSyncButtons sync={sync} ops={ops} />
    </div>
  ) : null;
  if (show === 'branch') return branchBar;

  return (
    <div
      className={label ? pane.repoSection : pane.repoSingle}
      data-testid="repo-section"
      data-cwd={cwd}
      data-collapsed={label ? collapsed || undefined : undefined}
    >
      {head}
      {headOnly ? null : (
        <>
          {/* 当前分支：改动说的都是这个分支上的工作区 */}
          {branchBar}
          {/* 同一仓库有多个 worktree（委派任务、agent 的 --worktree、自己 git worktree add 的）：可以切过去看 */}
          {liveWorktrees.length > 1 && viewing ? (
            <div className={styles.branchBar} data-testid="rail-worktree">
              <FolderGit2 size={13} aria-hidden />
              <Select
                size="sm"
                variant="ghost"
                value={viewing.path}
                options={liveWorktrees.map((w) => ({
                  value: w.path,
                  label: w.main
                    ? `${worktreeLabel(w)} · ${t('ui.session-workspace.main-worktree')}`
                    : w.delegate
                      ? `${worktreeLabel(w)} · ${t('ui.session-workspace.delegated-task')}`
                      : worktreeLabel(w),
                }))}
                menuMinWidth={220}
                title={viewing.path}
                aria-label={t('ui.session-workspace.switch-worktree')}
                data-testid="rail-worktree-select"
                onChange={(e) => pickWorktree(e.target.value)}
              />
            </div>
          ) : null}
          {elsewhere ? (
            <p className={pane.worktreeHint} data-testid="rail-worktree-hint">
              {t(
                'ui.session-workspace.assistant-changed-n-files-in-worktree',
                worktreeLabel(elsewhere.worktree),
                String(elsewhere.count),
              )}
              <button
                type="button"
                className={pane.link}
                data-testid="rail-worktree-hint-switch"
                onClick={() => pickWorktree(elsewhere.worktree.path)}
              >
                {t('ui.session-workspace.switch-to-it')}
              </button>
            </p>
          ) : null}
          <div className={`${styles.body} ${pane.repoBody}`} data-testid="git-list">
            {!shownGitFiles.length ? (
              <p className={styles.empty} data-testid="git-clean">
                {t('ui.session-workspace.working-tree-clean-nothing-to-commit')}
              </p>
            ) : !gitRows.length ? (
              <p className={styles.empty}>{t('ui.foundation.no-matching-files')}</p>
            ) : (
              (
                [
                  ['staged', t('ui.session-workspace.staged'), stagedRows],
                  ['unstaged', t('ui.session-workspace.unstaged'), unstagedRows],
                ] as const
              ).map(([area, groupLabel, list]) =>
                // 有文件的组都带组头（只有未暂存时也显示「未暂存」），一眼看出这些还没暂存
                !list.length ? null : (
                  <div key={area} className={pane.gitGroup} data-testid={`git-group-${area}`}>
                    <div className={pane.gitGroupHead}>
                      <span>{groupLabel}</span>
                      <span className={styles.count}>{list.length}</span>
                      <span className={styles.wbSpacer} />
                      {area === 'unstaged' ? (
                        <button
                          type="button"
                          className={styles.iconBtn}
                          disabled={ops.op !== null}
                          data-testid="git-group-unstaged-discard"
                          aria-label={t('ui.session-workspace.discard-all-unstaged-changes')}
                          onClick={() => void ops.discard(stagePaths(list, area))}
                        >
                          <Undo2 size={12} />
                        </button>
                      ) : null}
                      <button
                        type="button"
                        className={styles.iconBtn}
                        disabled={ops.op !== null}
                        data-testid={`git-group-${area}-toggle`}
                        aria-label={
                          area === 'staged'
                            ? t('ui.session-workspace.unstage-all')
                            : t('ui.session-workspace.stage-all')
                        }
                        onClick={() => void ops.stage(stagePaths(list, area), area !== 'staged')}
                      >
                        {area === 'staged' ? <Minus size={12} /> : <Plus size={12} />}
                      </button>
                    </div>
                    {list.map((r) => (
                      <GitRow
                        key={r.key}
                        entry={r.entry}
                        letter={r.letter}
                        area={r.area}
                        added={r.added}
                        removed={r.removed}
                        dragPath={resolveDragPath(r.entry.path, gitCwd)}
                        session={changeByRel.get(r.entry.path)}
                        selected={
                          previewKey?.startsWith('g:')
                            ? previewKey === r.key
                            : selectedRel === r.entry.path
                        }
                        onSelect={() => pickGit(r)}
                        onStage={() => void ops.stage(stagePaths([r], r.area), r.area !== 'staged')}
                        stageDisabled={ops.op !== null}
                        onDiscard={
                          r.area === 'unstaged'
                            ? () => void ops.discard(stagePaths([r], r.area))
                            : undefined
                        }
                      />
                    ))}
                  </div>
                ),
              )
            )}
            {git?.truncated ? (
              <p className={styles.empty}>{t('ui.session-workspace.diff-truncated')}</p>
            ) : null}
          </div>
          <GitCommitBox
            ops={ops}
            hasChanges={gitRows.length > 0}
            stagedCount={stagedCount}
            paths={commitPaths}
            onAskAssistant={askCommit}
          />
        </>
      )}
      {mine && previewSlot && previewFiles.some((f) => f.key === previewKey)
        ? createPortal(
            <FileReview
              hideFileTabs
              files={previewFiles}
              activeKey={previewKey!}
              cwd={gitCwd}
              onActiveKey={setPreviewKey}
              onClose={() => setPreviewKey(null)}
              onSaved={() => void refreshGit()}
              onRefresh={() => refreshGit()}
            />,
            previewSlot,
          )
        : null}
    </div>
  );
};
