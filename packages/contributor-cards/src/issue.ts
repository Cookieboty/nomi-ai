import { isBot } from './bots';
import { assignRarities } from './rarity';
import { impactScore } from './score';
import type {
  CardEdition,
  CardRole,
  IssueOptions,
  PublishedCard,
  RawContributor,
  RoleSignals,
} from './types';
import { CARD_REPO, RARITY_LABEL } from './types';

const MONTHS = ['Jan', 'Feb', 'Mar', 'Apr', 'May', 'Jun', 'Jul', 'Aug', 'Sep', 'Oct', 'Nov', 'Dec'];

export function sinceLabel(iso: string): string | null {
  const date = new Date(iso);
  if (Number.isNaN(date.getTime())) return null;
  const month = MONTHS[date.getUTCMonth()];
  if (!month) return null;
  return `Since ${month} ${date.getUTCFullYear()}`;
}

export function formatSerial(editionYear: number, index: number): string {
  return `NOMI-${editionYear}-#${String(index).padStart(4, '0')}`;
}

function sameLogin(a: string, b: string): boolean {
  return a.toLowerCase() === b.toLowerCase();
}

/** Maintainer：仓库所有者、admin/maintain 权限，或 CODEOWNERS 里覆盖仓库根的人。只显示这一档。 */
export function resolveRole(person: { id: number; login: string }, signals: RoleSignals): CardRole {
  if (
    (signals.ownerId != null && person.id === signals.ownerId) ||
    sameLogin(person.login, signals.ownerLogin)
  ) {
    return 'Maintainer';
  }
  if (signals.codeownersRootLogins.some((login) => sameLogin(login, person.login))) {
    return 'Maintainer';
  }
  if (signals.privilegedLogins?.some((login) => sameLogin(login, person.login))) {
    return 'Maintainer';
  }
  return 'Contributor';
}

interface Scored extends RawContributor {
  score: number;
  role: CardRole;
  firstContribution: string;
}

function byFirstContribution(a: Scored, b: Scored): number {
  const left = Date.parse(a.firstContribution);
  const right = Date.parse(b.firstContribution);
  if (left !== right) return left - right;
  if (a.login < b.login) return -1;
  if (a.login > b.login) return 1;
  return 0;
}

/**
 * 过滤 bot、丢掉 S < 1 的人，再分档、编号。
 * 序号按首次贡献从早到晚，同日再按 login ASCII，与分数无关。
 */
export function issueEdition(
  people: readonly RawContributor[],
  signals: RoleSignals,
  options: IssueOptions,
): CardEdition {
  const qualified: Scored[] = [];
  for (const person of people) {
    if (isBot(person.login, person.type)) continue;
    const score = impactScore(person);
    if (score < 1) continue;
    if (!person.firstContribution) continue;
    const since = sinceLabel(person.firstContribution);
    if (!since) continue;
    qualified.push({
      ...person,
      score,
      role: resolveRole(person, signals),
      firstContribution: person.firstContribution,
    });
  }

  const rarities = assignRarities(qualified);
  const ordered = qualified.slice().sort(byFirstContribution);
  const cards: PublishedCard[] = ordered.map((person, index) => {
    const rarity = rarities.get(person.id) ?? 'ink';
    const since = sinceLabel(person.firstContribution) ?? '';
    return {
      id: person.id,
      login: person.login,
      displayName: person.name?.trim() || person.login,
      avatarUrl: person.avatarUrl,
      role: person.role,
      rarity,
      rarityLabel: RARITY_LABEL[rarity],
      mergedPrs: person.mergedPrs,
      commits: person.commits,
      prReviews: person.prReviews,
      firstContribution: person.firstContribution,
      sinceLabel: since,
      serial: formatSerial(options.editionYear, index + 1),
    };
  });

  return {
    repo: CARD_REPO,
    editionYear: options.editionYear,
    generatedAt: options.generatedAt,
    permissions: options.permissions,
    cards,
  };
}
