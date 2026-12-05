import { CARD_HEIGHT, CARD_SLOGAN, CARD_WIDTH, type PublishedCard, type Rarity } from '../types';

import { WORDMARK_PATHS, WORDMARK_VIEWBOX, type WordmarkPath } from './wordmark';

const INK = '#33291F';
const CREAM = '#FCEFE1';
const WARM = '#6E5F4E';
const ORANGE = '#FB9466';
const ORANGE_DEEP = '#F17F4E';
const PEACH = '#F7A67C';
const PEACH_SOFT = '#FDBA94';

const SANS =
  "'PingFang SC', 'Microsoft YaHei', 'Noto Sans SC', 'Noto Sans CJK SC', 'Source Han Sans SC', 'Noto Sans', 'WenQuanYi Micro Hei', sans-serif";
const MONO =
  "ui-monospace, 'SFMono-Regular', 'Cascadia Mono', 'Segoe UI Mono', 'DejaVu Sans Mono', 'Noto Sans Mono', monospace";

export interface RenderCardOptions {
  /** data:image/… 或 https://avatars.githubusercontent.com/… ；其它地址忽略 */
  avatarHref?: string | null;
  /** 栅格化时改成机器上有的字体；默认留给系统字体栈 */
  fontFamily?: string | null;
  /** 单独保存的 SVG 带 title；嵌在页面里时关掉，避免和外面的无障碍名重复 */
  standalone?: boolean;
}

export function escapeXml(value: string): string {
  return value
    .replaceAll('&', '&amp;')
    .replaceAll('<', '&lt;')
    .replaceAll('>', '&gt;')
    .replaceAll('"', '&quot;')
    .replaceAll("'", '&apos;');
}

export function safeAvatarHref(href: string | null | undefined): string | null {
  if (!href) return null;
  if (href.startsWith('data:image/')) return href;
  try {
    const url = new URL(href);
    if (url.protocol === 'https:' && url.hostname === 'avatars.githubusercontent.com') return href;
  } catch {
    return null;
  }
  return null;
}

export function initials(displayName: string, login: string): string {
  const source = displayName.trim() || login.trim() || '?';
  const parts = source
    .split(/[\s._-]+/)
    .map((part) => part.replace(/^[^\p{L}\p{N}]+|[^\p{L}\p{N}]+$/gu, ''))
    .filter(Boolean);
  if (parts.length >= 2) {
    const first = [...(parts[0] ?? '')][0] ?? '';
    const second = [...(parts[1] ?? '')][0] ?? '';
    if (first && second && first.charCodeAt(0) < 128 && second.charCodeAt(0) < 128) {
      return (first + second).toUpperCase();
    }
  }
  const chars = [...source.replace(/\s/g, '')];
  const first = chars[0] ?? '?';
  if (first.charCodeAt(0) < 128) return first.toUpperCase();
  return first;
}

function estimatedWidth(text: string, size: number): number {
  let width = 0;
  for (const ch of text) {
    if (ch === ' ') width += size * 0.34;
    else if (ch.charCodeAt(0) > 255) width += size;
    else width += size * 0.56;
  }
  return width;
}

function fittedSize(text: string, preferred: number, maxWidth: number, minimum: number): number {
  const width = estimatedWidth(text, preferred);
  if (width <= maxWidth) return preferred;
  return Math.max(minimum, Math.floor((preferred * maxWidth) / width));
}

function wordmark(x: number, y: number, height: number): string {
  const scale = height / WORDMARK_VIEWBOX.height;
  const paths = WORDMARK_PATHS.map((path) => pathMarkup(path)).join('');
  return `<g transform="translate(${x} ${y}) scale(${scale})">${paths}</g>`;
}

function pathMarkup(path: WordmarkPath): string {
  const attrs = [
    `d="${path.d}"`,
    path.fill ? `fill="${path.fill}"` : '',
    path.stroke ? `stroke="${path.stroke}"` : '',
    path['stroke-width'] ? `stroke-width="${path['stroke-width']}"` : '',
    path['stroke-linecap'] ? `stroke-linecap="${path['stroke-linecap']}"` : '',
    path['stroke-linejoin'] ? `stroke-linejoin="${path['stroke-linejoin']}"` : '',
  ]
    .filter(Boolean)
    .join(' ');
  return `<path ${attrs}/>`;
}

function frame(rarity: Rarity, id: string): string {
  const outer = `x="16" y="16" width="718" height="1018" rx="22"`;
  if (rarity === 'core') {
    return [
      `<rect x="12" y="12" width="726" height="1026" rx="24" fill="none" stroke="url(#${id}-foil)" stroke-width="3.5"/>`,
      `<rect x="22" y="22" width="706" height="1006" rx="18" fill="none" stroke="${ORANGE_DEEP}" stroke-width="1" stroke-opacity="0.55"/>`,
    ].join('');
  }
  if (rarity === 'starlight') {
    return `<rect ${outer} fill="none" stroke="url(#${id}-foil)" stroke-width="2"/>`;
  }
  if (rarity === 'board') {
    return `<rect ${outer} fill="none" stroke="${PEACH}" stroke-width="1.75"/>`;
  }
  if (rarity === 'build') {
    return `<rect ${outer} fill="none" stroke="${WARM}" stroke-width="1.5"/>`;
  }
  return `<rect x="18" y="18" width="714" height="1014" rx="22" fill="none" stroke="${INK}" stroke-width="1"/>`;
}

function rarityColor(rarity: Rarity): string {
  if (rarity === 'core' || rarity === 'starlight' || rarity === 'board') return ORANGE_DEEP;
  if (rarity === 'build') return WARM;
  return INK;
}

function roleStroke(rarity: Rarity, role: PublishedCard['role']): string {
  if (role === 'Maintainer') return INK;
  if (rarity === 'core' || rarity === 'starlight' || rarity === 'board') return ORANGE;
  if (rarity === 'build') return WARM;
  return INK;
}

function statLabelColor(rarity: Rarity): string {
  if (rarity === 'core' || rarity === 'starlight') return ORANGE_DEEP;
  return WARM;
}

/**
 * 竖版 5:7 卡面。奶油底在卡内；橙色只用于高档箔边、稀有度字和字标星光。
 * 同一函数给应用、官网和样本用，避免两套版式。
 */
export function renderCardSvg(card: PublishedCard, options: RenderCardOptions = {}): string {
  const id = `c${card.serial.replace(/[^a-zA-Z0-9]/g, '')}${card.login.replace(/[^a-zA-Z0-9]/g, '')}`;
  const sans = options.fontFamily ? escapeXml(options.fontFamily) : SANS;
  const avatar = safeAvatarHref(options.avatarHref ?? null);
  const name = card.displayName.trim() || card.login;
  const nameSize = fittedSize(name, 52, 620, 28);
  const handle = `@${card.login}`;
  const handleSize = fittedSize(handle, 22, 640, 14);
  const raritySize = 16;
  const rarityWidth = estimatedWidth(card.rarityLabel, raritySize) + 32;
  const roleSize = 18;
  const roleWidth = Math.max(148, estimatedWidth(card.role, roleSize) + 48);
  const numberSize = [card.mergedPrs, card.commits, card.prReviews].some((n) => n > 9999) ? 32 : 40;
  const mark = initials(name, card.login);
  const markSize = [...mark].length > 1 ? 78 : 104;
  const foil = card.rarity === 'core' || card.rarity === 'starlight';
  const cx = CARD_WIDTH / 2;
  const avatarR = 146;
  const avatarCy = 292;
  const title = options.standalone
    ? `<title>${escapeXml(`${name} (@${card.login}) ${card.rarityLabel}`)}</title>`
    : '';

  const avatarBody = avatar
    ? `<image href="${escapeXml(avatar)}" x="${cx - avatarR}" y="${avatarCy - avatarR}" width="${avatarR * 2}" height="${avatarR * 2}" clip-path="url(#${id}-avatar)" preserveAspectRatio="xMidYMid slice"/>`
    : `<text x="${cx}" y="${avatarCy + markSize * 0.34}" text-anchor="middle" font-family="${sans}" font-size="${markSize}" font-weight="650" fill="${INK}">${escapeXml(mark)}</text>`;

  const rarityPill =
    card.rarity === 'ink'
      ? ''
      : `<rect x="${CARD_WIDTH - 48 - rarityWidth}" y="40" width="${rarityWidth}" height="34" rx="17" fill="none" stroke="${rarityColor(card.rarity)}" stroke-width="1.25"/>`;

  return `<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="${CARD_WIDTH}" height="${CARD_HEIGHT}" viewBox="0 0 ${CARD_WIDTH} ${CARD_HEIGHT}" role="img" ${options.standalone ? '' : 'aria-hidden="true" focusable="false"'} xml:lang="zh-Hans">
${title}
<defs>
  <clipPath id="${id}-card"><rect width="${CARD_WIDTH}" height="${CARD_HEIGHT}" rx="30"/></clipPath>
  <clipPath id="${id}-avatar"><circle cx="${cx}" cy="${avatarCy}" r="${avatarR}"/></clipPath>
  ${
    foil
      ? `<linearGradient id="${id}-foil" x1="0" y1="0" x2="1" y2="1">
    <stop offset="0" stop-color="${PEACH_SOFT}"/>
    <stop offset="0.48" stop-color="${ORANGE}"/>
    <stop offset="1" stop-color="${ORANGE_DEEP}"/>
  </linearGradient>`
      : ''
  }
</defs>
<g clip-path="url(#${id}-card)">
  <rect width="${CARD_WIDTH}" height="${CARD_HEIGHT}" fill="${CREAM}"/>
  ${frame(card.rarity, id)}
  ${wordmark(48, 36, 34)}
  ${rarityPill}
  <text x="${CARD_WIDTH - 48 - rarityWidth / 2}" y="63" text-anchor="middle" font-family="${sans}" font-size="${raritySize}" font-weight="600" fill="${rarityColor(card.rarity)}">${escapeXml(card.rarityLabel)}</text>
  <circle cx="${cx}" cy="${avatarCy}" r="${avatarR}" fill="${INK}" fill-opacity="0.045"/>
  ${avatarBody}
  <circle cx="${cx}" cy="${avatarCy}" r="${avatarR - 0.75}" fill="none" stroke="${roleStroke(card.rarity, card.role)}" stroke-width="1.5"/>
  <text x="${cx}" y="508" text-anchor="middle" font-family="${sans}" font-size="${nameSize}" font-weight="700" fill="${INK}">${escapeXml(name)}</text>
  <text x="${cx}" y="548" text-anchor="middle" font-family="${sans}" font-size="${handleSize}" fill="${WARM}">${escapeXml(handle)}</text>
  <rect x="${cx - roleWidth / 2}" y="568" width="${roleWidth}" height="40" rx="20" fill="none" stroke="${roleStroke(card.rarity, card.role)}" stroke-width="1.5"/>
  <text x="${cx}" y="594" text-anchor="middle" font-family="${sans}" font-size="${roleSize}" font-weight="600" fill="${INK}">${escapeXml(card.role)}</text>
  <line x1="72" y1="636" x2="678" y2="636" stroke="${INK}" stroke-opacity="0.16"/>
  ${stat(150, 'PR', card.mergedPrs, statLabelColor(card.rarity), numberSize, sans)}
  ${stat(cx, 'Commits', card.commits, statLabelColor(card.rarity), numberSize, sans)}
  ${stat(600, 'Reviews', card.prReviews, statLabelColor(card.rarity), numberSize, sans)}
  <circle cx="262" cy="708" r="2" fill="${WARM}"/>
  <circle cx="488" cy="708" r="2" fill="${WARM}"/>
  <line x1="72" y1="768" x2="678" y2="768" stroke="${INK}" stroke-opacity="0.16"/>
  <text x="${cx}" y="820" text-anchor="middle" font-family="${sans}" font-size="20" fill="${INK}">${escapeXml(card.sinceLabel)}</text>
  <text x="${cx}" y="858" text-anchor="middle" font-family="${MONO}" font-size="16" letter-spacing="0.08em" fill="${INK}">${escapeXml(card.serial)}</text>
  <line x1="210" y1="940" x2="540" y2="940" stroke="${card.rarity === 'ink' || card.rarity === 'build' ? INK : ORANGE}" stroke-opacity="${card.rarity === 'ink' ? '0.28' : '0.55'}"/>
  <text x="${cx}" y="984" text-anchor="middle" font-family="${sans}" font-size="16" fill="${WARM}">${escapeXml(CARD_SLOGAN)}</text>
</g>
</svg>
`;
}

function stat(
  x: number,
  label: string,
  value: number,
  labelColor: string,
  numberSize: number,
  sans: string,
): string {
  return [
    `<text x="${x}" y="692" text-anchor="middle" font-family="${sans}" font-size="13" letter-spacing="0.14em" fill="${labelColor}">${label}</text>`,
    `<text x="${x}" y="738" text-anchor="middle" font-family="${MONO}" font-size="${numberSize}" font-weight="650" fill="${INK}">${value}</text>`,
  ].join('');
}
