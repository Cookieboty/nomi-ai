import type { ContributionEvent, RoleSignals } from '../types';

import {
  eventsFromCollected,
  signalsFromMeta,
  type CommitNode,
  type IssueNode,
  type PullNode,
} from './map';

const ENDPOINT = 'https://api.github.com/graphql';
const OWNER = 'Cookieboty';
const NAME = 'nomi-ai';

export type FetchFailureReason = 'unauthenticated' | 'rate_limited' | 'http';

export type FetchContributionsResult =
  | {
      ok: true;
      events: ContributionEvent[];
      signals: RoleSignals;
      permissions: 'resolved' | 'unavailable';
    }
  | { ok: false; reason: FetchFailureReason; message: string };

interface GraphQlError {
  message?: string;
  type?: string;
}

interface GraphQlBody<T> {
  data?: T;
  errors?: GraphQlError[];
}

const ACTOR = `
  login
  __typename
  ... on User { databaseId name avatarUrl }
  ... on Bot { databaseId avatarUrl }
  ... on Organization { databaseId avatarUrl }
  ... on Mannequin { databaseId avatarUrl }
`;

const COMMIT_QUERY = `
  query($cursor: String) {
    repository(owner: "${OWNER}", name: "${NAME}") {
      defaultBranchRef {
        target {
          ... on Commit {
            history(first: 100, after: $cursor) {
              pageInfo { hasNextPage endCursor }
              nodes { oid authoredDate author { user { login databaseId name avatarUrl } } }
            }
          }
        }
      }
    }
  }
`;

const PULL_QUERY = `
  query($cursor: String) {
    repository(owner: "${OWNER}", name: "${NAME}") {
      pullRequests(states: MERGED, first: 25, after: $cursor) {
        pageInfo { hasNextPage endCursor }
        nodes {
          number
          mergedAt
          author { ${ACTOR} }
          reviews(first: 100) {
            pageInfo { hasNextPage endCursor }
            nodes { databaseId state submittedAt author { ${ACTOR} } }
          }
        }
      }
    }
  }
`;

const REVIEW_QUERY = `
  query($number: Int!, $cursor: String) {
    repository(owner: "${OWNER}", name: "${NAME}") {
      pullRequest(number: $number) {
        reviews(first: 100, after: $cursor) {
          pageInfo { hasNextPage endCursor }
          nodes { databaseId state submittedAt author { ${ACTOR} } }
        }
      }
    }
  }
`;

const ISSUE_QUERY = `
  query($cursor: String) {
    repository(owner: "${OWNER}", name: "${NAME}") {
      issues(states: CLOSED, first: 100, after: $cursor) {
        pageInfo { hasNextPage endCursor }
        nodes { number createdAt author { ${ACTOR} } }
      }
    }
  }
`;

const META_QUERY = `
  query {
    repository(owner: "${OWNER}", name: "${NAME}") {
      owner { login __typename ... on User { databaseId } ... on Organization { databaseId } }
      github: object(expression: "HEAD:.github/CODEOWNERS") { ... on Blob { text } }
      root: object(expression: "HEAD:CODEOWNERS") { ... on Blob { text } }
      docs: object(expression: "HEAD:docs/CODEOWNERS") { ... on Blob { text } }
    }
  }
`;

const COLLAB_QUERY = `
  query($cursor: String) {
    repository(owner: "${OWNER}", name: "${NAME}") {
      collaborators(first: 100, after: $cursor) {
        pageInfo { hasNextPage endCursor }
        edges { permission node { login } }
      }
    }
  }
`;

export interface FetchContributionsOptions {
  token: string | null;
  fetchImpl?: typeof fetch;
}

/**
 * 拉取本仓库的合并 PR、默认分支提交、已提交的 review、已关闭的 issue。
 * 没有 token、被限流或中途失败时不返回半份数据。
 */
export async function fetchContributions(
  options: FetchContributionsOptions,
): Promise<FetchContributionsResult> {
  if (!options.token) {
    return {
      ok: false,
      reason: 'unauthenticated',
      message:
        'GitHub API needs a token (GITHUB_TOKEN or GH_TOKEN, or `gh auth token`). Unauthenticated GraphQL cannot finish a full snapshot, so no partial cards are issued.',
    };
  }
  const fetchImpl = options.fetchImpl ?? fetch;
  const gql = makeClient(fetchImpl, options.token);

  try {
    const meta = await gql<MetaData>(META_QUERY, {});
    const commits = await paginate<CommitNode, CommitPage>(gql, COMMIT_QUERY, (data) => {
      const history = data.repository?.defaultBranchRef?.target?.history;
      return { nodes: history?.nodes ?? [], page: history?.pageInfo };
    });
    const pulls = await collectPulls(gql);
    const issues = await paginate<IssueNode, IssuePage>(gql, ISSUE_QUERY, (data) => ({
      nodes: data.repository?.issues?.nodes ?? [],
      page: data.repository?.issues?.pageInfo,
    }));
    const collaborators = await collectCollaborators(gql);
    const codeowners =
      meta.repository?.github?.text ??
      meta.repository?.root?.text ??
      meta.repository?.docs?.text ??
      null;
    const owner = meta.repository?.owner;
    return {
      ok: true,
      events: eventsFromCollected({ commits, pullRequests: pulls, issues }),
      signals: signalsFromMeta({
        ownerLogin: owner?.login ?? 'Cookieboty',
        ownerId: typeof owner?.databaseId === 'number' ? owner.databaseId : null,
        codeownersText: codeowners,
        collaborators,
      }),
      permissions: collaborators == null ? 'unavailable' : 'resolved',
    };
  } catch (error) {
    if (error instanceof GitHubRequestError) {
      return { ok: false, reason: error.reason, message: error.message };
    }
    return {
      ok: false,
      reason: 'http',
      message: error instanceof Error ? error.message : 'GitHub request failed.',
    };
  }
}

interface Gql {
  <T>(query: string, variables: Record<string, unknown>): Promise<T>;
}

class GitHubRequestError extends Error {
  constructor(
    readonly reason: FetchFailureReason,
    message: string,
  ) {
    super(message);
  }
}

function makeClient(fetchImpl: typeof fetch, token: string): Gql {
  return async function gql<T>(query: string, variables: Record<string, unknown>): Promise<T> {
    let response: Response;
    try {
      response = await fetchImpl(ENDPOINT, {
        method: 'POST',
        headers: {
          Authorization: `Bearer ${token}`,
          'Content-Type': 'application/json',
          'User-Agent': 'nomi-contributor-cards',
          Accept: 'application/json',
        },
        body: JSON.stringify({ query, variables }),
      });
    } catch (error) {
      throw new GitHubRequestError(
        'http',
        error instanceof Error ? error.message : 'GitHub request failed.',
      );
    }
    if (response.status === 401) {
      throw new GitHubRequestError(
        'unauthenticated',
        'GitHub rejected the token. No partial cards are issued.',
      );
    }
    if (response.status === 403 || response.status === 429) {
      throw new GitHubRequestError(
        'rate_limited',
        'GitHub rate limit reached. No partial cards are issued.',
      );
    }
    if (!response.ok) {
      throw new GitHubRequestError('http', `GitHub responded ${response.status}.`);
    }
    const body = (await response.json()) as GraphQlBody<T>;
    const blocked = (body.errors ?? []).some((item) =>
      /rate limit|abuse/i.test(item.message ?? item.type ?? ''),
    );
    if (blocked) {
      throw new GitHubRequestError(
        'rate_limited',
        'GitHub rate limit reached. No partial cards are issued.',
      );
    }
    if (!body.data) {
      throw new GitHubRequestError('http', body.errors?.[0]?.message ?? 'GitHub returned no data.');
    }
    return body.data;
  };
}

interface PageInfo {
  hasNextPage?: boolean;
  endCursor?: string | null;
}

async function paginate<T, TPage>(
  gql: Gql,
  query: string,
  pick: (data: TPage) => { nodes: Array<T | null> | null | undefined; page?: PageInfo | null },
): Promise<T[]> {
  const collected: T[] = [];
  let cursor: string | null = null;
  for (;;) {
    const data = await gql<TPage>(query, { cursor });
    const { nodes, page } = pick(data);
    for (const node of nodes ?? []) if (node) collected.push(node);
    if (!page?.hasNextPage || !page.endCursor) return collected;
    cursor = page.endCursor;
  }
}

interface CommitPage {
  repository?: {
    defaultBranchRef?: {
      target?: { history?: { pageInfo?: PageInfo; nodes?: CommitNode[] } };
    } | null;
  };
}

interface PullPage {
  repository?: {
    pullRequests?: { pageInfo?: PageInfo; nodes?: PullNode[] };
  };
}

interface IssuePage {
  repository?: {
    issues?: { pageInfo?: PageInfo; nodes?: IssueNode[] };
  };
}

interface MetaData {
  repository?: {
    owner?: { login?: string; databaseId?: number };
    github?: { text?: string | null } | null;
    root?: { text?: string | null } | null;
    docs?: { text?: string | null } | null;
  };
}

interface ReviewPage {
  repository?: {
    pullRequest?: {
      reviews?: {
        pageInfo?: PageInfo;
        nodes?: PullNode['reviews'] extends infer R
          ? R extends { nodes?: infer N }
            ? N
            : never
          : never;
      };
    } | null;
  };
}

async function collectPulls(gql: Gql): Promise<PullNode[]> {
  const pulls = await paginate<PullNode, PullPage>(gql, PULL_QUERY, (data) => ({
    nodes: data.repository?.pullRequests?.nodes,
    page: data.repository?.pullRequests?.pageInfo,
  }));
  for (const pull of pulls) {
    const connection = pull.reviews;
    if (!connection || pull.number == null) continue;
    let page = (connection as { pageInfo?: PageInfo }).pageInfo;
    const nodes = [...(connection.nodes ?? [])];
    while (page?.hasNextPage && page.endCursor) {
      const more = await gql<ReviewPage>(REVIEW_QUERY, {
        number: pull.number,
        cursor: page.endCursor,
      });
      const reviews = more.repository?.pullRequest?.reviews;
      for (const node of reviews?.nodes ?? []) nodes.push(node as never);
      page = reviews?.pageInfo;
    }
    pull.reviews = { nodes };
  }
  return pulls;
}

interface CollabPage {
  repository?: {
    collaborators?: {
      pageInfo?: PageInfo;
      edges?: Array<{ permission?: string; node?: { login?: string } } | null>;
    };
  };
}

async function collectCollaborators(
  gql: Gql,
): Promise<Array<{ login: string; permission: string }> | null> {
  try {
    const people: Array<{ login: string; permission: string }> = [];
    let cursor: string | null = null;
    for (;;) {
      const data: CollabPage = await gql(COLLAB_QUERY, { cursor });
      const connection = data.repository?.collaborators;
      if (!connection) return null;
      for (const edge of connection.edges ?? []) {
        if (edge?.node?.login && edge.permission) {
          people.push({ login: edge.node.login, permission: edge.permission });
        }
      }
      if (!connection.pageInfo?.hasNextPage || !connection.pageInfo.endCursor) return people;
      cursor = connection.pageInfo.endCursor;
    }
  } catch (error) {
    if (error instanceof GitHubRequestError && error.reason !== 'http') throw error;
    return null;
  }
}
