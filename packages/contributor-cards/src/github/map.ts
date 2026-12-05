import { codeownersRootLogins } from '../codeowners';
import type { ContributionEvent, ContributorIdentity, RoleSignals } from '../types';

export interface ActorNode {
  login?: string | null;
  __typename?: string | null;
  databaseId?: number | null;
  name?: string | null;
  avatarUrl?: string | null;
}

export interface CommitNode {
  oid?: string | null;
  authoredDate?: string | null;
  author?: { user?: ActorNode | null } | null;
}

export interface ReviewNode {
  databaseId?: number | null;
  state?: string | null;
  submittedAt?: string | null;
  author?: ActorNode | null;
}

export interface PullNode {
  number?: number | null;
  mergedAt?: string | null;
  author?: ActorNode | null;
  reviews?: { nodes?: Array<ReviewNode | null> | null } | null;
}

export interface IssueNode {
  number?: number | null;
  createdAt?: string | null;
  author?: ActorNode | null;
}

const SUBMITTED_REVIEW = new Set(['APPROVED', 'CHANGES_REQUESTED', 'COMMENTED', 'DISMISSED']);

export function actorToIdentity(actor: ActorNode | null | undefined): ContributorIdentity | null {
  if (!actor?.login || typeof actor.databaseId !== 'number') return null;
  return {
    id: actor.databaseId,
    login: actor.login,
    name: actor.name ?? null,
    type: actor.__typename || 'User',
    avatarUrl: actor.avatarUrl ?? null,
  };
}

function push(
  events: ContributionEvent[],
  kind: ContributionEvent['kind'],
  key: string,
  at: string | null | undefined,
  actor: ActorNode | null | undefined,
): void {
  const user = actorToIdentity(actor);
  if (!user || !at) return;
  events.push({ key, kind, at, user });
}

/** 只保留已合并的 PR、已提交的 review、以及带 GitHub 用户的提交与已关闭 issue。 */
export function eventsFromCollected(input: {
  commits?: readonly CommitNode[];
  pullRequests?: readonly PullNode[];
  issues?: readonly IssueNode[];
}): ContributionEvent[] {
  const events: ContributionEvent[] = [];
  for (const commit of input.commits ?? []) {
    if (!commit.oid) continue;
    push(events, 'commit', `commit:${commit.oid}`, commit.authoredDate, commit.author?.user);
  }
  for (const pull of input.pullRequests ?? []) {
    if (pull.number == null || !pull.mergedAt) continue;
    push(events, 'merged_pr', `pr:${pull.number}`, pull.mergedAt, pull.author);
    for (const review of pull.reviews?.nodes ?? []) {
      if (!review?.databaseId || !review.submittedAt) continue;
      if (!review.state || !SUBMITTED_REVIEW.has(review.state)) continue;
      push(events, 'review', `review:${review.databaseId}`, review.submittedAt, review.author);
    }
  }
  for (const issue of input.issues ?? []) {
    if (issue.number == null) continue;
    push(events, 'closed_issue', `issue:${issue.number}`, issue.createdAt, issue.author);
  }
  return events;
}

export function signalsFromMeta(input: {
  ownerLogin: string;
  ownerId: number | null;
  codeownersText: string | null;
  collaborators: Array<{ login: string; permission: string }> | null;
}): RoleSignals {
  const privileged =
    input.collaborators == null
      ? null
      : input.collaborators
          .filter((person) => person.permission === 'ADMIN' || person.permission === 'MAINTAIN')
          .map((person) => person.login);
  return {
    ownerId: input.ownerId,
    ownerLogin: input.ownerLogin,
    privilegedLogins: privileged,
    codeownersRootLogins: input.codeownersText ? codeownersRootLogins(input.codeownersText) : [],
  };
}
