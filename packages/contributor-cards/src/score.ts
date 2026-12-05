/** 非负整数。非法值按 0。 */
export function asCount(value: number): number {
  if (!Number.isFinite(value) || value <= 0) return 0;
  return Math.floor(value);
}

export interface ScoreInput {
  mergedPrs: number;
  commits: number;
  prReviews: number;
  closedIssues: number;
}

/**
 * S = 10×merged_PRs + 2×min(commits, 200) + 4×pr_reviews + 3×closed_issues_authored
 * 卡面仍显示真实 commits，封顶只发生在这里。
 */
export function impactScore(input: ScoreInput): number {
  const mergedPrs = asCount(input.mergedPrs);
  const commits = Math.min(asCount(input.commits), 200);
  const prReviews = asCount(input.prReviews);
  const closedIssues = asCount(input.closedIssues);
  return 10 * mergedPrs + 2 * commits + 4 * prReviews + 3 * closedIssues;
}
