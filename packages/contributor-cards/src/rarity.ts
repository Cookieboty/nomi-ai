import type { CardRole, Rarity } from './types';

export interface RankedPerson {
  id: number;
  login: string;
  score: number;
  firstContribution: string;
  role: CardRole;
}

/**
 * 百分位用「分数 ≤ 本人」的人数 / 合格人数。
 * 同分的人共享这一档里更高的百分位，所以并列会进更高的档，而不是被拆开。
 */
export function percentileOf(score: number, scores: readonly number[]): number {
  if (scores.length === 0) return 0;
  const atMost = scores.filter((item) => item <= score).length;
  return (100 * atMost) / scores.length;
}

function contributionTime(iso: string): number {
  const time = Date.parse(iso);
  return Number.isNaN(time) ? Number.POSITIVE_INFINITY : time;
}

/** 分数降序；再并列时首次贡献更早；再按 login 的 ASCII 升序。 */
export function compareTie(a: RankedPerson, b: RankedPerson): number {
  if (b.score !== a.score) return b.score - a.score;
  const time = contributionTime(a.firstContribution) - contributionTime(b.firstContribution);
  if (time !== 0) return time;
  if (a.login < b.login) return -1;
  if (a.login > b.login) return 1;
  return 0;
}

/**
 * 五档，从高到低：
 * 1. 核心：Maintainer，或非 Maintainer 但百分位 ≥ 95 且 S ≥ 30
 * 2. 星光：百分位 ≥ 80 且 S ≥ 15。合格人数 < 5 时，S 最高的非核心恰好 1 人
 *    （用上面的并列规则挑出一人，不把整组同分都升上去）若 S ≥ 15 则升为星光
 * 3. 看板：百分位 ≥ 50 且 S ≥ 8
 * 4. 拼装：百分位 ≥ 20，或 S ≥ 5
 * 5. 墨迹：其余合格者
 */
export function assignRarities(people: readonly RankedPerson[]): Map<number, Rarity> {
  const scores = people.map((person) => person.score);
  const core = new Set(
    people
      .filter(
        (person) =>
          person.role === 'Maintainer' ||
          (percentileOf(person.score, scores) >= 95 && person.score >= 30),
      )
      .map((person) => person.id),
  );

  let starlightException: number | null = null;
  if (people.length < 5) {
    const top = people
      .filter((person) => !core.has(person.id))
      .slice()
      .sort(compareTie)[0];
    if (top && top.score >= 15) starlightException = top.id;
  }

  const assigned = new Map<number, Rarity>();
  for (const person of people) {
    const percentile = percentileOf(person.score, scores);
    if (core.has(person.id)) assigned.set(person.id, 'core');
    else if (person.id === starlightException || (percentile >= 80 && person.score >= 15))
      assigned.set(person.id, 'starlight');
    else if (percentile >= 50 && person.score >= 8) assigned.set(person.id, 'board');
    else if (percentile >= 20 || person.score >= 5) assigned.set(person.id, 'build');
    else assigned.set(person.id, 'ink');
  }
  return assigned;
}
