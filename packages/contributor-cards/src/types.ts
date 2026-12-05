/** Cookieboty/nomi-ai（GitHub 上的规范名；与 Cookieboty/nomi 是同一仓库） */
export const CARD_REPO = 'Cookieboty/nomi-ai';

/** 卡面口号，不得改写（docs/BRAND.md） */
export const CARD_SLOGAN = '让每一种 AI 能力，都为你所用。';

export const CARD_WIDTH = 750;
export const CARD_HEIGHT = 1050;
/** 分享 PNG @2x */
export const CARD_SHARE_WIDTH = 1500;
export const CARD_SHARE_HEIGHT = 2100;

export type CardRole = 'Maintainer' | 'Contributor';

export type Rarity = 'core' | 'starlight' | 'board' | 'build' | 'ink';

export const RARITY_LABEL: Record<Rarity, string> = {
  core: '核心 · Core',
  starlight: '星光 · Starlight',
  board: '看板 · Board',
  build: '拼装 · Build',
  ink: '墨迹 · Ink',
};

/** 计入前的一条贡献。同一 key 只计一次。 */
export interface ContributionEvent {
  key: string;
  kind: 'commit' | 'merged_pr' | 'review' | 'closed_issue';
  at: string;
  user: ContributorIdentity;
}

export interface ContributorIdentity {
  id: number;
  login: string;
  name: string | null;
  /** GitHub account type: User, Bot, Organization, … */
  type: string;
  avatarUrl: string | null;
}

/** 按 GitHub 用户 id 聚合后、尚未计分的人 */
export interface RawContributor {
  id: number;
  login: string;
  name: string | null;
  type: string;
  avatarUrl: string | null;
  mergedPrs: number;
  commits: number;
  prReviews: number;
  closedIssues: number;
  firstContribution: string | null;
}

/**
 * 维护者信号。`privilegedLogins === null` 表示权限接口不可用
 * （未登录或无权限），此时只认仓库所有者与覆盖仓库根的 CODEOWNERS。
 */
export interface RoleSignals {
  ownerId: number | null;
  ownerLogin: string;
  privilegedLogins: string[] | null;
  codeownersRootLogins: string[];
}

export interface IssueOptions {
  editionYear: number;
  generatedAt: string;
  permissions: 'resolved' | 'unavailable';
}

/** 发给卡面与两个产品入口的快照。不含分数与百分位，避免被当成排行榜。 */
export interface PublishedCard {
  id: number;
  login: string;
  displayName: string;
  avatarUrl: string | null;
  role: CardRole;
  rarity: Rarity;
  rarityLabel: string;
  mergedPrs: number;
  /** 真实提交数（计分另有 200 封顶，卡面不封顶） */
  commits: number;
  prReviews: number;
  firstContribution: string;
  sinceLabel: string;
  serial: string;
}

export interface CardEdition {
  repo: typeof CARD_REPO;
  editionYear: number;
  generatedAt: string;
  permissions: 'resolved' | 'unavailable';
  cards: PublishedCard[];
}
