import { isBot } from './bots';
import { asCount } from './score';
import type { ContributionEvent, RawContributor } from './types';

function earlier(a: string | null, b: string): string {
  if (!a) return b;
  const left = Date.parse(a);
  const right = Date.parse(b);
  if (Number.isNaN(right)) return a;
  if (Number.isNaN(left)) return b;
  return right < left ? b : a;
}

/** 按 GitHub 用户 id 聚合。bot 不计入，同一 key 不重复计。 */
export function aggregateContributions(events: readonly ContributionEvent[]): RawContributor[] {
  const seen = new Set<string>();
  const byId = new Map<number, RawContributor>();

  for (const event of events) {
    const { user } = event;
    if (!user.login || !Number.isFinite(user.id)) continue;
    if (isBot(user.login, user.type)) continue;
    if (seen.has(event.key)) continue;
    seen.add(event.key);

    const current = byId.get(user.id) ?? {
      id: user.id,
      login: user.login,
      name: user.name,
      type: user.type || 'User',
      avatarUrl: user.avatarUrl,
      mergedPrs: 0,
      commits: 0,
      prReviews: 0,
      closedIssues: 0,
      firstContribution: null,
    };
    current.login = user.login || current.login;
    if (user.name?.trim()) current.name = user.name;
    if (user.avatarUrl) current.avatarUrl = user.avatarUrl;
    if (event.kind === 'merged_pr') current.mergedPrs += 1;
    else if (event.kind === 'commit') current.commits += 1;
    else if (event.kind === 'review') current.prReviews += 1;
    else current.closedIssues += 1;
    if (event.at) current.firstContribution = earlier(current.firstContribution, event.at);
    byId.set(user.id, current);
  }

  return [...byId.values()].map((person) => ({
    ...person,
    mergedPrs: asCount(person.mergedPrs),
    commits: asCount(person.commits),
    prReviews: asCount(person.prReviews),
    closedIssues: asCount(person.closedIssues),
  }));
}
