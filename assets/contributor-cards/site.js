// src/types.ts
var CARD_SLOGAN = "\u8BA9\u6BCF\u4E00\u79CD AI \u80FD\u529B\uFF0C\u90FD\u4E3A\u4F60\u6240\u7528\u3002";
var CARD_WIDTH = 750;
var CARD_HEIGHT = 1050;
var CARD_SHARE_WIDTH = 1500;
var CARD_SHARE_HEIGHT = 2100;

// src/svg/rasterize.ts
async function rasterizeSvgToPng(svg, width = CARD_SHARE_WIDTH, height = CARD_SHARE_HEIGHT) {
  const blob = new Blob([svg], { type: "image/svg+xml;charset=utf-8" });
  const url = URL.createObjectURL(blob);
  try {
    const image = new Image();
    image.decoding = "sync";
    await new Promise((resolve, reject) => {
      image.onload = () => resolve();
      image.onerror = () => reject(new Error("Could not draw the card."));
      image.src = url;
    });
    const canvas = document.createElement("canvas");
    canvas.width = width;
    canvas.height = height;
    const context = canvas.getContext("2d");
    if (!context) throw new Error("Could not draw the card.");
    context.drawImage(image, 0, 0, width, height);
    const png = await new Promise((resolve) => {
      canvas.toBlob((result) => resolve(result), "image/png");
    });
    if (!png) throw new Error("Could not draw the card.");
    return png;
  } finally {
    URL.revokeObjectURL(url);
  }
}

// src/svg/wordmark.ts
var WORDMARK_VIEWBOX = { height: 256 };
var WORDMARK_PATHS = [
  {
    d: "M84 104 C96 96 112 104 120 128 C128 154 138 188 156 196",
    fill: "none",
    stroke: "#F7A67C",
    "stroke-width": "30",
    "stroke-linecap": "round"
  },
  {
    d: "M48 200 C48 120 64 70 100 70 C140 70 142 196 180 196 C204 196 214 176 214 150",
    fill: "none",
    stroke: "#33291F",
    "stroke-width": "40",
    "stroke-linecap": "round",
    "stroke-linejoin": "round"
  },
  {
    d: "M200 30 C203 50 210 57 230 60 C210 63 203 70 200 90 C197 70 190 63 170 60 C190 57 197 50 200 30 Z",
    fill: "#FB9466"
  },
  {
    d: "M288.084 177.056Q284.256 177.056 282.21 174.94400000000002Q280.164 172.832 280.164 168.872V90.332Q280.164 86.24 282.21 84.062Q284.256 81.884 287.556 81.884Q290.592 81.884 292.11 83.006Q293.628 84.128 295.74 86.768L346.296 152.372H342.86400000000003V89.93599999999999Q342.86400000000003 86.10799999999999 344.91 83.996Q346.956 81.884 350.784 81.884Q354.612 81.884 356.592 83.996Q358.572 86.10799999999999 358.572 89.93599999999999V169.136Q358.572 172.832 356.724 174.94400000000002Q354.876 177.056 351.70799999999997 177.056Q348.672 177.056 346.89 175.868Q345.108 174.68 342.996 172.04L292.572 106.43599999999999H295.872V168.872Q295.872 172.832 293.892 174.94400000000002Q291.912 177.056 288.084 177.056Z",
    fill: "#33291F"
  },
  {
    d: "M404.752 177.32Q394.71999999999997 177.32 387.328 173.228Q379.936 169.136 375.844 161.546Q371.752 153.956 371.752 143.66Q371.752 135.872 374.062 129.734Q376.372 123.596 380.728 119.174Q385.084 114.752 391.156 112.442Q397.228 110.13199999999999 404.752 110.13199999999999Q414.784 110.13199999999999 422.176 114.22399999999999Q429.568 118.316 433.65999999999997 125.84Q437.752 133.364 437.752 143.66Q437.752 151.448 435.442 157.652Q433.132 163.856 428.776 168.278Q424.42 172.7 418.348 175.01Q412.276 177.32 404.752 177.32ZM404.752 164.78Q409.63599999999997 164.78 413.332 162.404Q417.028 160.028 419.074 155.34199999999998Q421.12 150.656 421.12 143.66Q421.12 133.1 416.632 127.886Q412.144 122.672 404.752 122.672Q399.868 122.672 396.172 124.982Q392.476 127.292 390.43 131.978Q388.384 136.664 388.384 143.66Q388.384 154.088 392.872 159.434Q397.36 164.78 404.752 164.78Z",
    fill: "#33291F"
  },
  {
    d: "M457.79600000000005 177.056Q453.836 177.056 451.72400000000005 174.878Q449.612 172.7 449.612 168.608V118.71199999999999Q449.612 114.62 451.72400000000005 112.50800000000001Q453.836 110.396 457.66400000000004 110.396Q461.492 110.396 463.60400000000004 112.50800000000001Q465.716 114.62 465.716 118.71199999999999V128.348L464.264 124.388Q466.90400000000005 117.788 472.44800000000004 113.96Q477.992 110.13199999999999 485.648 110.13199999999999Q493.43600000000004 110.13199999999999 498.452 113.828Q503.468 117.524 505.44800000000004 125.18H503.6Q506.24 118.184 512.312 114.15799999999999Q518.384 110.13199999999999 526.3040000000001 110.13199999999999Q533.696 110.13199999999999 538.514 113.036Q543.332 115.94 545.7080000000001 121.814Q548.0840000000001 127.68799999999999 548.0840000000001 136.664V168.608Q548.0840000000001 172.7 545.9060000000001 174.878Q543.7280000000001 177.056 539.768 177.056Q535.808 177.056 533.696 174.878Q531.5840000000001 172.7 531.5840000000001 168.608V137.324Q531.5840000000001 129.932 529.142 126.5Q526.7 123.068 520.892 123.068Q514.424 123.068 510.728 127.62199999999999Q507.03200000000004 132.176 507.03200000000004 140.228V168.608Q507.03200000000004 172.7 504.9200000000001 174.878Q502.80800000000005 177.056 498.848 177.056Q494.88800000000003 177.056 492.71000000000004 174.878Q490.53200000000004 172.7 490.53200000000004 168.608V137.324Q490.53200000000004 129.932 488.09000000000003 126.5Q485.648 123.068 479.97200000000004 123.068Q473.504 123.068 469.808 127.62199999999999Q466.112 132.176 466.112 140.228V168.608Q466.112 177.056 457.79600000000005 177.056Z",
    fill: "#33291F"
  },
  {
    d: "M571.296 176.924Q567.336 176.924 565.224 174.548Q563.1120000000001 172.172 563.1120000000001 167.948V119.50399999999999Q563.1120000000001 115.148 565.224 112.838Q567.336 110.52799999999999 571.296 110.52799999999999Q575.2560000000001 110.52799999999999 577.4340000000001 112.838Q579.6120000000001 115.148 579.6120000000001 119.50399999999999V167.948Q579.6120000000001 172.172 577.5 174.548Q575.388 176.924 571.296 176.924ZM571.296 98.252Q566.676 98.252 564.1020000000001 95.942Q561.528 93.63199999999999 561.528 89.53999999999999Q561.528 85.316 564.1020000000001 83.072Q566.676 80.82799999999999 571.296 80.82799999999999Q576.048 80.82799999999999 578.556 83.072Q581.0640000000001 85.316 581.0640000000001 89.53999999999999Q581.0640000000001 93.63199999999999 578.556 95.942Q576.048 98.252 571.296 98.252Z",
    fill: "#33291F"
  }
];

// src/svg/render.ts
var INK = "#33291F";
var CREAM = "#FCEFE1";
var WARM = "#6E5F4E";
var ORANGE = "#FB9466";
var ORANGE_DEEP = "#F17F4E";
var PEACH = "#F7A67C";
var PEACH_SOFT = "#FDBA94";
var SANS = '"PingFang SC", "Microsoft YaHei", "Noto Sans SC", "Noto Sans CJK SC", "Source Han Sans SC", "Noto Sans", "WenQuanYi Micro Hei", sans-serif';
var MONO = 'ui-monospace, "SFMono-Regular", "Cascadia Mono", "Segoe UI Mono", "DejaVu Sans Mono", "Noto Sans Mono", monospace';
function escapeXml(value) {
  return value.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;").replaceAll('"', "&quot;").replaceAll("'", "&apos;");
}
function safeAvatarHref(href) {
  if (!href) return null;
  if (href.startsWith("data:image/")) return href;
  try {
    const url = new URL(href);
    if (url.protocol === "https:" && url.hostname === "avatars.githubusercontent.com") return href;
  } catch {
    return null;
  }
  return null;
}
function initials(displayName, login) {
  const source = displayName.trim() || login.trim() || "?";
  const parts = source.split(/[\s._-]+/).map((part) => part.replace(/^[^\p{L}\p{N}]+|[^\p{L}\p{N}]+$/gu, "")).filter(Boolean);
  if (parts.length >= 2) {
    const first2 = [...parts[0] ?? ""][0] ?? "";
    const second = [...parts[1] ?? ""][0] ?? "";
    if (first2 && second && first2.charCodeAt(0) < 128 && second.charCodeAt(0) < 128) {
      return (first2 + second).toUpperCase();
    }
  }
  const chars = [...source.replace(/\s/g, "")];
  const first = chars[0] ?? "?";
  if (first.charCodeAt(0) < 128) return first.toUpperCase();
  return first;
}
function estimatedWidth(text, size) {
  let width = 0;
  for (const ch of text) {
    if (ch === " ") width += size * 0.34;
    else if (ch.charCodeAt(0) > 255) width += size;
    else width += size * 0.56;
  }
  return width;
}
function fittedSize(text, preferred, maxWidth, minimum) {
  const width = estimatedWidth(text, preferred);
  if (width <= maxWidth) return preferred;
  return Math.max(minimum, Math.floor(preferred * maxWidth / width));
}
function wordmark(x, y, height) {
  const scale = height / WORDMARK_VIEWBOX.height;
  const paths = WORDMARK_PATHS.map((path) => pathMarkup(path)).join("");
  return `<g transform="translate(${x} ${y}) scale(${scale})">${paths}</g>`;
}
function pathMarkup(path) {
  const attrs = [
    `d="${path.d}"`,
    path.fill ? `fill="${path.fill}"` : "",
    path.stroke ? `stroke="${path.stroke}"` : "",
    path["stroke-width"] ? `stroke-width="${path["stroke-width"]}"` : "",
    path["stroke-linecap"] ? `stroke-linecap="${path["stroke-linecap"]}"` : "",
    path["stroke-linejoin"] ? `stroke-linejoin="${path["stroke-linejoin"]}"` : ""
  ].filter(Boolean).join(" ");
  return `<path ${attrs}/>`;
}
function frame(rarity, id) {
  const outer = `x="16" y="16" width="718" height="1018" rx="22"`;
  if (rarity === "core") {
    return [
      `<rect x="12" y="12" width="726" height="1026" rx="24" fill="none" stroke="url(#${id}-foil)" stroke-width="3.5"/>`,
      `<rect x="22" y="22" width="706" height="1006" rx="18" fill="none" stroke="${ORANGE_DEEP}" stroke-width="1" stroke-opacity="0.55"/>`
    ].join("");
  }
  if (rarity === "starlight") {
    return `<rect ${outer} fill="none" stroke="url(#${id}-foil)" stroke-width="2"/>`;
  }
  if (rarity === "board") {
    return `<rect ${outer} fill="none" stroke="${PEACH}" stroke-width="1.75"/>`;
  }
  if (rarity === "build") {
    return `<rect ${outer} fill="none" stroke="${WARM}" stroke-width="1.5"/>`;
  }
  return `<rect x="18" y="18" width="714" height="1014" rx="22" fill="none" stroke="${INK}" stroke-width="1"/>`;
}
function rarityColor(rarity) {
  if (rarity === "core" || rarity === "starlight" || rarity === "board") return ORANGE_DEEP;
  if (rarity === "build") return WARM;
  return INK;
}
function roleStroke(rarity, role) {
  if (role === "Maintainer") return INK;
  if (rarity === "core" || rarity === "starlight" || rarity === "board") return ORANGE;
  if (rarity === "build") return WARM;
  return INK;
}
function statLabelColor(rarity) {
  if (rarity === "core" || rarity === "starlight") return ORANGE_DEEP;
  return WARM;
}
function renderCardSvg(card, options = {}) {
  const id = `c${card.serial.replace(/[^a-zA-Z0-9]/g, "")}${card.login.replace(/[^a-zA-Z0-9]/g, "")}`;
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
  const foil = card.rarity === "core" || card.rarity === "starlight";
  const cx = CARD_WIDTH / 2;
  const avatarR = 146;
  const avatarCy = 292;
  const title = options.standalone ? `<title>${escapeXml(`${name} (@${card.login}) ${card.rarityLabel}`)}</title>` : "";
  const avatarBody = avatar ? `<image href="${escapeXml(avatar)}" x="${cx - avatarR}" y="${avatarCy - avatarR}" width="${avatarR * 2}" height="${avatarR * 2}" clip-path="url(#${id}-avatar)" preserveAspectRatio="xMidYMid slice"/>` : `<text x="${cx}" y="${avatarCy + markSize * 0.34}" text-anchor="middle" font-family="${sans}" font-size="${markSize}" font-weight="650" fill="${INK}">${escapeXml(mark)}</text>`;
  const rarityPill = card.rarity === "ink" ? "" : `<rect x="${CARD_WIDTH - 48 - rarityWidth}" y="40" width="${rarityWidth}" height="34" rx="17" fill="none" stroke="${rarityColor(card.rarity)}" stroke-width="1.25"/>`;
  return `<?xml version="1.0" encoding="UTF-8"?>
<svg xmlns="http://www.w3.org/2000/svg" xmlns:xlink="http://www.w3.org/1999/xlink" width="${CARD_WIDTH}" height="${CARD_HEIGHT}" viewBox="0 0 ${CARD_WIDTH} ${CARD_HEIGHT}" role="img" ${options.standalone ? "" : 'aria-hidden="true" focusable="false"'} xml:lang="zh-Hans">
${title}
<defs>
  <clipPath id="${id}-card"><rect width="${CARD_WIDTH}" height="${CARD_HEIGHT}" rx="30"/></clipPath>
  <clipPath id="${id}-avatar"><circle cx="${cx}" cy="${avatarCy}" r="${avatarR}"/></clipPath>
  ${foil ? `<linearGradient id="${id}-foil" x1="0" y1="0" x2="1" y2="1">
    <stop offset="0" stop-color="${PEACH_SOFT}"/>
    <stop offset="0.48" stop-color="${ORANGE}"/>
    <stop offset="1" stop-color="${ORANGE_DEEP}"/>
  </linearGradient>` : ""}
  <filter id="${id}-paper" x="0" y="0" width="100%" height="100%">
    <feTurbulence type="fractalNoise" baseFrequency="0.85" numOctaves="2" seed="3" result="noise"/>
    <feColorMatrix in="noise" type="matrix" values="0 0 0 0 0.2  0 0 0 0 0.16  0 0 0 0 0.12  0 0 0 0.05 0"/>
  </filter>
</defs>
<g clip-path="url(#${id}-card)">
  <rect width="${CARD_WIDTH}" height="${CARD_HEIGHT}" fill="${CREAM}"/>
  <rect width="${CARD_WIDTH}" height="${CARD_HEIGHT}" filter="url(#${id}-paper)"/>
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
  ${stat(150, "PR", card.mergedPrs, statLabelColor(card.rarity), numberSize, sans)}
  ${stat(cx, "Commits", card.commits, statLabelColor(card.rarity), numberSize, sans)}
  ${stat(600, "Reviews", card.prReviews, statLabelColor(card.rarity), numberSize, sans)}
  <circle cx="262" cy="708" r="2" fill="${WARM}"/>
  <circle cx="488" cy="708" r="2" fill="${WARM}"/>
  <line x1="72" y1="768" x2="678" y2="768" stroke="${INK}" stroke-opacity="0.16"/>
  <text x="${cx}" y="820" text-anchor="middle" font-family="${sans}" font-size="20" fill="${INK}">${escapeXml(card.sinceLabel)}</text>
  <text x="${cx}" y="858" text-anchor="middle" font-family="${MONO}" font-size="16" letter-spacing="0.08em" fill="${INK}">${escapeXml(card.serial)}</text>
  <line x1="210" y1="940" x2="540" y2="940" stroke="${card.rarity === "ink" || card.rarity === "build" ? INK : ORANGE}" stroke-opacity="${card.rarity === "ink" ? "0.28" : "0.55"}"/>
  <text x="${cx}" y="984" text-anchor="middle" font-family="${sans}" font-size="16" fill="${WARM}">${escapeXml(CARD_SLOGAN)}</text>
</g>
</svg>
`;
}
function stat(x, label2, value, labelColor, numberSize, sans) {
  return [
    `<text x="${x}" y="692" text-anchor="middle" font-family="${sans}" font-size="13" letter-spacing="0.14em" fill="${labelColor}">${label2}</text>`,
    `<text x="${x}" y="738" text-anchor="middle" font-family="${MONO}" font-size="${numberSize}" font-weight="650" fill="${INK}">${value}</text>`
  ].join("");
}

// src/site.ts
var root = document.querySelector("[data-contributor-cards]");
if (root) void boot(root);
async function boot(host) {
  const cardsUrl = host.dataset.cards;
  const status = host.querySelector("[data-contrib-status]");
  const detail = host.querySelector("[data-contrib-detail]");
  const wall = host.querySelector("[data-contrib-wall]");
  const form = host.querySelector("[data-contrib-lookup]");
  const input = host.querySelector("[data-contrib-login]");
  if (!cardsUrl || !wall || !detail) return;
  let edition;
  try {
    const response = await fetch(cardsUrl);
    if (!response.ok) throw new Error(String(response.status));
    edition = await response.json();
  } catch {
    if (status) status.textContent = label(host, "load", "Could not load this edition.");
    return;
  }
  const base = new URL(".", new URL(cardsUrl, document.baseURI));
  const cards = Array.isArray(edition.cards) ? edition.cards : [];
  if (cards.length === 0) {
    if (status)
      status.textContent = label(host, "empty", "This snapshot has no contributor cards yet.");
    return;
  }
  const meta = host.querySelector("[data-contrib-meta]");
  if (meta) {
    const day = (edition.generatedAt || "").slice(0, 10);
    meta.textContent = meta.textContent.replace("{0}", String(edition.editionYear)).replace("{1}", String(cards.length)).replace("{2}", day);
  }
  const show = (card) => {
    detail.hidden = false;
    detail.replaceChildren(detailView(host, card, base));
    if (status) status.textContent = "";
    detail.scrollIntoView({ block: "nearest" });
  };
  for (const card of cards) wall.append(wallButton(card, base, () => show(card)));
  form?.addEventListener("submit", (event) => {
    event.preventDefault();
    const login = input?.value.trim().replace(/^@/, "") ?? "";
    const card = cards.find((item) => item.login.toLowerCase() === login.toLowerCase());
    if (!card) {
      detail.hidden = true;
      detail.replaceChildren();
      if (status) {
        status.textContent = label(host, "missing", "This snapshot has no card for that account.");
      }
      return;
    }
    show(card);
  });
}
function label(host, name, fallback) {
  return host.querySelector(`[data-label="${name}"]`)?.textContent?.trim() || fallback;
}
function wallButton(card, base, onSelect) {
  const button2 = document.createElement("button");
  button2.type = "button";
  button2.className = "contrib-person";
  const img = document.createElement("img");
  img.alt = "";
  img.width = 180;
  img.height = 252;
  if (card.svg) img.src = new URL(card.svg, base).href;
  const caption = document.createElement("span");
  caption.textContent = `${card.displayName} (@${card.login})`;
  button2.append(img, caption);
  button2.addEventListener("click", onSelect);
  return button2;
}
function detailView(host, card, base) {
  const fragment = document.createDocumentFragment();
  const img = document.createElement("img");
  img.className = "contrib-detail-card";
  img.width = 375;
  img.height = 525;
  img.alt = `${card.displayName} (@${card.login})`;
  if (card.svg) img.src = new URL(card.svg, base).href;
  const actions = document.createElement("div");
  actions.className = "contrib-actions";
  const svgButton = button(label(host, "svg", "Download SVG"), () => void downloadSvg(card, base));
  const pngButton = button(label(host, "png", "Download PNG"), () => void downloadPng(card, base));
  actions.append(svgButton, pngButton);
  fragment.append(img, actions);
  return fragment;
}
function button(text, onClick) {
  const element = document.createElement("button");
  element.type = "button";
  element.className = "btn btn-ghost";
  element.textContent = text;
  element.addEventListener("click", onClick);
  return element;
}
async function downloadSvg(card, base) {
  if (!card.svg) return;
  const response = await fetch(new URL(card.svg, base));
  const blob = new Blob([await response.text()], { type: "image/svg+xml;charset=utf-8" });
  saveBlob(blob, fileName(card, "svg"));
}
async function downloadPng(card, base) {
  const svg = card.svg ? await (await fetch(new URL(card.svg, base))).text() : renderCardSvg(card, { avatarHref: card.avatarUrl, standalone: true });
  const png = await rasterizeSvgToPng(svg, CARD_SHARE_WIDTH, CARD_SHARE_HEIGHT);
  saveBlob(png, fileName(card, "png"));
}
function fileName(card, ext) {
  const serial = card.serial.replace("#", "");
  return `${serial}-${card.login}.${ext}`;
}
function saveBlob(blob, name) {
  const url = URL.createObjectURL(blob);
  const link = document.createElement("a");
  link.href = url;
  link.download = name;
  link.click();
  URL.revokeObjectURL(url);
}

export { fileName };
