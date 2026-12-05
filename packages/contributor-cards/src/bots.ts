/**
 * 排除 bot / app：type 为 Bot，login 含 `[bot]`，或以 bot 结尾 / 把 bot 当作独立片段
 * （dependabot、renovate[bot]）。
 * 不按任意子串排除：那样会把规格点名的仓库所有者 Cookieboty 也排除掉。
 */
export function isBot(login: string, type?: string | null): boolean {
  if ((type ?? '').toLowerCase() === 'bot') return true;
  const value = login.toLowerCase();
  if (value.includes('[bot]')) return true;
  return value.endsWith('bot') || /(^|[^a-z0-9])bot([^a-z0-9]|$)/.test(value);
}
