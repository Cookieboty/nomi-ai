/* eslint-disable no-console -- asset generator CLI */
/**
 * Refresh the small, checked-in brand subset; no LobeHub package ships at runtime.
 * npm pack @lobehub/icons-static-svg@1.102.0, extract it, then:
 * node scripts/icons/update-brands.mjs /path/to/extracted/package
 * Also refreshes the standalone Go island's Tabler badges from the installed dependency.
 */
import fs from 'node:fs';
import path from 'node:path';
import { fileURLToPath } from 'node:url';

import { repoPath } from '@nomi-ai/repo-paths';

const source = process.argv[2];
if (!source) throw new Error('Pass the extracted @lobehub/icons-static-svg package directory.');
const version = '1.102.0';
if (JSON.parse(fs.readFileSync(path.join(source, 'package.json'), 'utf8')).version !== version) {
  throw new Error(`Expected @lobehub/icons-static-svg ${version}`);
}

// Provider marks and product marks are deliberately separate.
const selection = {
  openai: 'openai',
  anthropic: 'anthropic',
  claude: 'claude-color',
  claudecode: 'claudecode-color',
  codex: 'codex',
  'codex-color': 'codex-color',
  gemini: 'gemini-color',
  geminicli: 'geminicli',
  deepseek: 'deepseek-color',
  kimi: 'kimi-color',
  zhipu: 'zhipu-color',
  qwen: 'qwen-color',
  doubao: 'doubao-color',
  minimax: 'minimax-color',
  xai: 'xai',
  grok: 'grok',
  openrouter: 'openrouter',
  opencode: 'opencode',
  'opencode-go': 'opencode',
  siliconcloud: 'siliconcloud-color',
  ollama: 'ollama',
  lmstudio: 'lmstudio',
};
const icons = {};
for (const [id, file] of Object.entries(selection)) {
  let svg = fs
    .readFileSync(path.join(source, 'icons', `${file}.svg`), 'utf8')
    .replace(/<title>.*?<\/title>/g, '')
    .replace(/\s(?:height|width)="1em"|\sstyle="[^"]*"/g, '')
    .trim();
  if (id === 'codex-color') {
    // The upstream colour asset includes a white avatar tile. Keep its original
    // gradient mark, removing the tile so sidebar Agent icons stay transparent.
    svg = svg
      .replace(/<path[^>]*fill="#fff"[^>]*><\/path>/, '')
      .replace('viewBox="0 0 24 24"', 'viewBox="3 3 18 18"');
  }
  if (/<(?:script|foreignObject)|\bon\w+=|`|\$\{|https?:\/\/(?!www\.w3\.org)/i.test(svg)) {
    throw new Error(`Unexpected active or remote SVG content: ${id}`);
  }
  // Kimi mixes a theme-sensitive K with a blue dot. Mask the K, then overlay
  // the original fixed-colour layer so the accent is preserved in both themes.
  const mixed = file.endsWith('-color') && svg.includes('currentColor');
  icons[id] = {
    svg,
    mono: !file.endsWith('-color') || mixed,
    ...(mixed ? { colorSvg: svg.replaceAll('currentColor', 'transparent') } : {}),
  };
}
// No Amux mark is available in LobeHub; retain the project's existing asset.
icons.amux = {
  mono: true,
  svg: '<svg fill="currentColor" viewBox="4 -3 120 120" xmlns="http://www.w3.org/2000/svg"><path d="M4 96 C4 96, 24 12, 64 12 C104 12, 124 96, 124 96 Q124 102, 118 102 C94 102, 92 64, 64 64 C36 64, 34 102, 10 102 Q4 102, 4 96 Z"></path></svg>',
};
// Official RouterOne mark (ROUTERONE_MARK_PATH + evenodd + squareViewBox); not in LobeHub.
icons.routerone = {
  mono: true,
  svg: '<svg fill="currentColor" viewBox="15.6175 14.946 570.054 570.054" xmlns="http://www.w3.org/2000/svg"><path fill-rule="evenodd" d="M53.684 16.796C51.32 19.409 51.047 515.964 53.408 517.924C54.469 518.805 99.053 519.143 234.158 519.296L413.5 519.5L413.764 552.25C413.924 572.12 414.402 585 414.979 585C416.047 585 418.231 583.177 436 567.45C442.875 561.365 455.925 549.899 465 541.97C474.075 534.041 481.725 527.316 482 527.027C482.275 526.737 486.322 523.125 490.994 519C495.666 514.875 501.291 509.873 503.494 507.884C512.608 499.657 535.862 479.06 542.797 473.072L550.242 466.643L541.371 458.134C522.18 439.724 481.723 400.73 467.009 386.459C458.479 378.186 444.75 364.941 436.5 357.025C428.25 349.11 420.469 341.591 419.21 340.317C417.95 339.042 416.487 338 415.96 338C415.372 338 414.983 348.366 414.956 364.75L414.911 391.5L408.815 385C405.462 381.425 392.128 366.8 379.183 352.5C366.239 338.2 354.803 325.672 353.77 324.661C350.928 321.877 351.658 320.767 358 318.233C370.836 313.103 374.799 311.287 381.519 307.458C453.856 266.235 477.417 171.392 434.174 95.5C414.127 60.317 379.194 33.159 339.5 21.898C315.88 15.196 324.912 15.581 183.434 15.242C59.615 14.946 55.313 14.997 53.684 16.796ZM165.743 123.188C164.079 124.43 163.999 131.983 164.243 265.5L164.5 406.5L231.25 406.757C272.369 406.915 298 406.654 298 406.075C298 405.559 294.288 400.758 289.75 395.407C285.212 390.056 277.9 381.315 273.5 375.982C269.1 370.65 261.91 362.06 257.523 356.893C253.135 351.727 248.635 346.409 247.523 345.075C246.41 343.741 243.475 340.364 241 337.571C238.525 334.777 234.758 330.356 232.63 327.746L228.759 323L221.334 323C214.784 323 213.62 322.711 211.455 320.545L209 318.091L209 276.045C209 235.333 209.063 233.937 211 232C212.935 230.065 214.333 230 254.042 230C303.275 230 309.702 229.142 321.477 221.002C336.701 210.479 344.265 196.113 344.38 177.5C344.54 151.633 329.614 131.799 304.437 124.42C296.476 122.087 168.737 120.952 165.743 123.188Z"></path></svg>',
};
// Built-in geometric mark for Antigravity CLI (no external package asset).
icons.antigravity = {
  mono: false,
  svg: '<svg viewBox="0 0 24 24" xmlns="http://www.w3.org/2000/svg"><defs><linearGradient id="nomi-antigravity-grad" x1="3" y1="21" x2="21" y2="3" gradientUnits="userSpaceOnUse"><stop offset="0%" stop-color="#4285F4"/><stop offset="55%" stop-color="#3186FF"/><stop offset="100%" stop-color="#00BFA5"/></linearGradient></defs><path d="M12 2.5C9.6 2.5 7.8 4.4 6.5 7.6L2.4 18.2C1.9 19.5 2.7 21 4.1 21C5.2 21 6.1 20.3 6.6 19.2C7.9 16.4 9.8 14.5 12 14.5C14.2 14.5 16.1 16.4 17.4 19.2C17.9 20.3 18.8 21 19.9 21C21.3 21 22.1 19.5 21.6 18.2L17.5 7.6C16.2 4.4 14.4 2.5 12 2.5ZM12 6.8C12.9 6.8 13.7 7.6 14.4 9.4L15.7 12.7C14.6 11.9 13.3 11.4 12 11.4C10.7 11.4 9.4 11.9 8.3 12.7L9.6 9.4C10.3 7.6 11.1 6.8 12 6.8Z" fill="url(#nomi-antigravity-grad)" fill-rule="evenodd"/></svg>',
};
const header = `/**
 * Generated by scripts/icons/update-brands.mjs; do not edit.
 * @lobehub/icons-static-svg ${version} · MIT · Copyright (c) 2023 LobeHub.
 * Logos belong to their respective owners. Amux retains the existing local asset.
 * RouterOne uses the official mark from routerone.ai/brand/routerone-logo.svg.
 */
export interface BrandSvg {
  svg: string;
  mono: boolean;
  /** Fixed-colour accents layered over a theme-sensitive monochrome mark. */
  colorSvg?: string;
}

`;
fs.writeFileSync(
  repoPath('packages/ui/src/brand/icons.ts'),
  `${header}export const BRAND_ICONS: Readonly<Record<string, BrandSvg>> = ${JSON.stringify(icons, null, 2)};\n`,
);

const endpointBrands = {
  claude: 'claudecode',
  codex: 'codex-color',
  dsh: 'deepseek',
  grok: 'grok',
  gemini: 'gemini',
  kimi: 'kimi',
  minimax: 'minimax',
  antigravity: 'antigravity',
};
const ep = Object.fromEntries(Object.entries(endpointBrands).map(([key, id]) => [key, icons[id]]));
const islandFile = repoPath('apps/desktop-go/internal/core/companion/island/island.html');
let island = fs.readFileSync(islandFile, 'utf8');
const start = island.indexOf('      // agents 的图标块');
const end = island.indexOf('      // 角标：', start);
if (start < 0 || end < 0) throw new Error('Missing island brand section markers');
const section = `      // agents 的图标块（由 scripts/icons/update-brands.mjs 生成；LobeHub ${version}，MIT）
      const EP = JSON.parse(String.raw\`${JSON.stringify(ep)}\`);
      function epTile(ep) {
        const mark = EP[ep];
        const s = h('span', 'ep');
        s.setAttribute('aria-hidden', 'true');
        const uri = svg => 'url("data:image/svg+xml;utf8,' + encodeURIComponent(svg) + '")';
        if (mark.mono) {
          Object.assign(s.style, { backgroundColor: 'currentColor', maskImage: uri(mark.svg), WebkitMaskImage: uri(mark.svg) });
          if (mark.colorSvg) {
            const accent = h('span', 'ep-accent');
            accent.style.backgroundImage = uri(mark.colorSvg);
            s.append(accent);
          }
        } else s.style.backgroundImage = uri(mark.svg);
        return s;
      }
`;
island = island.slice(0, start) + section + island.slice(end);

const tablerDir = path.resolve(
  path.dirname(fileURLToPath(import.meta.resolve('@tabler/icons-react'))),
  '../esm/icons',
);
const badges = {
  done: 'Check',
  failed: 'ExclamationMark',
  attention: 'ExclamationMark',
  approval: 'ExclamationMark',
  running: 'Loader2',
  message: 'Heart',
  reminder: 'ClockHour4',
  close: 'X',
};
const nodes = Object.fromEntries(
  Object.entries(badges).map(([id, icon]) => {
    const code = fs.readFileSync(path.join(tablerDir, `Icon${icon}.mjs`), 'utf8');
    const node = JSON.parse(code.match(/const __iconNode = (.+);/)[1]);
    return [id, node.map(([tag, { key: _key, ...attrs }]) => [tag, attrs])];
  }),
);
const badgeStart = island.indexOf('      // 角标图标');
const badgeEnd = island.indexOf('      function icon(', badgeStart);
if (badgeStart < 0 || badgeEnd < 0) throw new Error('Missing island badge section markers');
island =
  island.slice(0, badgeStart) +
  `      // 角标图标（Tabler 3.52.0，MIT；按需静态提取）\n      const ICON = ${JSON.stringify(nodes)};\n` +
  island.slice(badgeEnd);
fs.writeFileSync(islandFile, island);
console.log(`Updated ${Object.keys(icons).length} brand assets and the standalone island.`);
