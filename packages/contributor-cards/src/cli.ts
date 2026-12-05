/**
 * 生成某一版贡献者卡。
 *
 *   pnpm --filter @nomi-ai/contributor-cards generate
 *
 * 需要 GitHub token（GITHUB_TOKEN、GH_TOKEN，或已登录的 gh）。
 * 未登录或被限流时退出，不写半份快照。
 *
 * 产物：
 * - packages/contributor-cards/src/edition.json：应用内嵌的快照（头像仍是 URL）
 * - docs/contributor-cards/samples：示意卡与这一版的 SVG/PNG，给评审对照
 * - docs/contributor-cards/site-export：官网静态文件（edition.json + 内嵌头像的 SVG）
 *   拷到 gh-pages 的 assets/contributor-cards/，再跑 node scripts/build-seo.mjs
 */
import { execFileSync } from 'node:child_process';
import { existsSync, mkdirSync, writeFileSync } from 'node:fs';
import { dirname, join } from 'node:path';

import { repoPath } from '@nomi-ai/repo-paths';

import { aggregateContributions } from './aggregate';
import { fetchContributions } from './github/client';
import { issueEdition } from './issue';
import { renderCardSvg } from './svg/render';
import { CARD_SHARE_WIDTH, RARITY_LABEL, type CardEdition, type PublishedCard } from './types';

const FONTS = [
  '/usr/share/fonts/truetype/wqy/wqy-microhei.ttc',
  '/usr/share/fonts/truetype/noto/NotoSans-Regular.ttf',
  '/usr/share/fonts/truetype/noto/NotoSans-Bold.ttf',
  '/usr/share/fonts/truetype/dejavu/DejaVuSansMono.ttf',
].filter((file) => existsSync(file));

const RASTER_FONT = 'WenQuanYi Micro Hei';

function token(): string | null {
  const fromEnv = process.env.GITHUB_TOKEN || process.env.GH_TOKEN;
  if (fromEnv) return fromEnv;
  try {
    const value = execFileSync('gh', ['auth', 'token'], { encoding: 'utf8' }).trim();
    return value || null;
  } catch {
    return null;
  }
}

function arg(name: string, fallback: string): string {
  const index = process.argv.indexOf(name);
  const value = index >= 0 ? process.argv[index + 1] : undefined;
  return value || fallback;
}

async function avatarData(url: string | null): Promise<string | null> {
  if (!url) return null;
  try {
    const response = await fetch(url);
    if (!response.ok) return null;
    const type = response.headers.get('content-type')?.split(';')[0] ?? '';
    if (!type.startsWith('image/')) return null;
    const bytes = Buffer.from(await response.arrayBuffer());
    return `data:${type};base64,${bytes.toString('base64')}`;
  } catch {
    return null;
  }
}

async function writePng(svg: string, file: string): Promise<void> {
  const { Resvg } = await import('@resvg/resvg-js');
  const rendered = new Resvg(svg, {
    fitTo: { mode: 'width', value: CARD_SHARE_WIDTH },
    font: {
      fontFiles: FONTS,
      loadSystemFonts: false,
      defaultFontFamily: RASTER_FONT,
    },
  }).render();
  writeFileSync(file, rendered.asPng());
}

function writeSvgPair(card: PublishedCard, fileBase: string, avatarHref: string | null): string {
  const svg = renderCardSvg(card, { avatarHref, standalone: true });
  writeFileSync(`${fileBase}.svg`, svg);
  return svg;
}

const FIXTURES: PublishedCard[] = [
  {
    id: 1,
    login: 'example-maint',
    displayName: 'Lin X.',
    avatarUrl: null,
    role: 'Maintainer',
    rarity: 'core',
    rarityLabel: RARITY_LABEL.core,
    mergedPrs: 48,
    commits: 612,
    prReviews: 91,
    firstContribution: '2025-05-01T00:00:00.000Z',
    sinceLabel: 'Since May 2025',
    serial: 'NOMI-2026-#0001',
  },
  {
    id: 2,
    login: 'example-dev',
    displayName: 'Aria Y.',
    avatarUrl: null,
    role: 'Contributor',
    rarity: 'starlight',
    rarityLabel: RARITY_LABEL.starlight,
    mergedPrs: 12,
    commits: 87,
    prReviews: 19,
    firstContribution: '2025-08-01T00:00:00.000Z',
    sinceLabel: 'Since Aug 2025',
    serial: 'NOMI-2026-#0004',
  },
  {
    id: 3,
    login: 'example-board',
    displayName: 'Min J.',
    avatarUrl: null,
    role: 'Contributor',
    rarity: 'board',
    rarityLabel: RARITY_LABEL.board,
    mergedPrs: 4,
    commits: 20,
    prReviews: 2,
    firstContribution: '2025-09-01T00:00:00.000Z',
    sinceLabel: 'Since Sep 2025',
    serial: 'NOMI-2026-#0006',
  },
  {
    id: 4,
    login: 'example-build',
    displayName: 'Ren',
    avatarUrl: null,
    role: 'Contributor',
    rarity: 'build',
    rarityLabel: RARITY_LABEL.build,
    mergedPrs: 1,
    commits: 6,
    prReviews: 0,
    firstContribution: '2025-10-01T00:00:00.000Z',
    sinceLabel: 'Since Oct 2025',
    serial: 'NOMI-2026-#0008',
  },
  {
    id: 5,
    login: 'example-new',
    displayName: 'Kai',
    avatarUrl: null,
    role: 'Contributor',
    rarity: 'ink',
    rarityLabel: RARITY_LABEL.ink,
    mergedPrs: 1,
    commits: 3,
    prReviews: 0,
    firstContribution: '2025-11-01T00:00:00.000Z',
    sinceLabel: 'Since Nov 2025',
    serial: 'NOMI-2026-#0009',
  },
];

async function writeCardFiles(
  card: PublishedCard,
  directory: string,
  name: string,
  avatarHref: string | null,
): Promise<void> {
  mkdirSync(directory, { recursive: true });
  const base = join(directory, name);
  writeSvgPair(card, base, avatarHref);
  const raster = renderCardSvg(card, {
    avatarHref,
    standalone: true,
    fontFamily: RASTER_FONT,
  });
  await writePng(raster, `${base}.png`);
}

async function main(): Promise<void> {
  const snapshotFile = arg('snapshot', repoPath('packages/contributor-cards/src/edition.json'));
  const samplesDir = arg('samples', repoPath('docs/contributor-cards/samples'));
  const siteDir = arg('site', repoPath('docs/contributor-cards/site-export'));
  const editionYear = Number(arg('year', String(new Date().getUTCFullYear())));

  for (const card of FIXTURES) {
    await writeCardFiles(card, join(samplesDir, 'fixtures'), card.rarity, null);
  }
  process.stdout.write(`Wrote fixture cards to ${join(samplesDir, 'fixtures')}\n`);

  const fetched = await fetchContributions({ token: token() });
  if (!fetched.ok) {
    console.error(`${fetched.reason}: ${fetched.message}`);
    process.exitCode = 1;
    return;
  }

  const edition: CardEdition = issueEdition(
    aggregateContributions(fetched.events),
    fetched.signals,
    {
      editionYear,
      generatedAt: new Date().toISOString(),
      permissions: fetched.permissions,
    },
  );
  mkdirSync(dirname(snapshotFile), { recursive: true });
  writeFileSync(snapshotFile, `${JSON.stringify(edition, null, 2)}\n`);
  process.stdout.write(`Wrote ${edition.cards.length} cards to ${snapshotFile}\n`);

  const svgDir = join(siteDir, 'svg');
  mkdirSync(svgDir, { recursive: true });
  mkdirSync(join(samplesDir, 'edition'), { recursive: true });
  const siteCards = [];
  for (const card of edition.cards) {
    const avatar = await avatarData(card.avatarUrl);
    const file = `${card.serial.replace(/\D/g, '').slice(-4)}-${card.login}.svg`;
    const svg = renderCardSvg(card, { avatarHref: avatar, standalone: true });
    writeFileSync(join(svgDir, file), svg);
    const raster = renderCardSvg(card, {
      avatarHref: avatar,
      standalone: true,
      fontFamily: RASTER_FONT,
    });
    await writePng(raster, join(samplesDir, 'edition', file.replace(/\.svg$/, '.png')));
    writeFileSync(join(samplesDir, 'edition', file), svg);
    siteCards.push({ ...card, svg: `svg/${file}` });
  }
  const siteEdition = { ...edition, cards: siteCards };
  writeFileSync(join(siteDir, 'edition.json'), `${JSON.stringify(siteEdition, null, 2)}\n`);
  process.stdout.write(`Wrote site export to ${siteDir}\n`);
}

void main();
