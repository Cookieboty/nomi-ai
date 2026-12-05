import { rasterizeSvgToPng } from './svg/rasterize';
import { renderCardSvg } from './svg/render';
import { CARD_SHARE_HEIGHT, CARD_SHARE_WIDTH, type PublishedCard } from './types';

interface SiteCard extends PublishedCard {
  /** 相对 edition.json 所在目录的 SVG */
  svg?: string;
}

interface SiteEdition {
  editionYear: number;
  generatedAt: string;
  cards: SiteCard[];
}

const root = document.querySelector<HTMLElement>('[data-contributor-cards]');
if (root) void boot(root);

async function boot(host: HTMLElement): Promise<void> {
  const cardsUrl = host.dataset.cards;
  const status = host.querySelector<HTMLElement>('[data-contrib-status]');
  const detail = host.querySelector<HTMLElement>('[data-contrib-detail]');
  const wall = host.querySelector<HTMLElement>('[data-contrib-wall]');
  const form = host.querySelector<HTMLFormElement>('[data-contrib-lookup]');
  const input = host.querySelector<HTMLInputElement>('[data-contrib-login]');
  if (!cardsUrl || !wall || !detail) return;

  let edition: SiteEdition;
  try {
    const response = await fetch(cardsUrl);
    if (!response.ok) throw new Error(String(response.status));
    edition = (await response.json()) as SiteEdition;
  } catch {
    if (status) status.textContent = label(host, 'load', 'Could not load this edition.');
    return;
  }

  const base = new URL('.', new URL(cardsUrl, document.baseURI));
  const cards = Array.isArray(edition.cards) ? edition.cards : [];
  if (cards.length === 0) {
    if (status)
      status.textContent = label(host, 'empty', 'This snapshot has no contributor cards yet.');
    return;
  }

  const meta = host.querySelector<HTMLElement>('[data-contrib-meta]');
  if (meta) {
    const day = (edition.generatedAt || '').slice(0, 10);
    meta.textContent = meta.textContent
      .replace('{0}', String(edition.editionYear))
      .replace('{1}', String(cards.length))
      .replace('{2}', day);
  }

  const show = (card: SiteCard): void => {
    detail.hidden = false;
    detail.replaceChildren(detailView(host, card, base));
    if (status) status.textContent = '';
    detail.scrollIntoView({ block: 'nearest' });
  };

  for (const card of cards) wall.append(wallButton(card, base, () => show(card)));

  form?.addEventListener('submit', (event) => {
    event.preventDefault();
    const login = input?.value.trim().replace(/^@/, '') ?? '';
    const card = cards.find((item) => item.login.toLowerCase() === login.toLowerCase());
    if (!card) {
      detail.hidden = true;
      detail.replaceChildren();
      if (status) {
        status.textContent = label(host, 'missing', 'This snapshot has no card for that account.');
      }
      return;
    }
    show(card);
  });
}

function label(host: HTMLElement, name: string, fallback: string): string {
  return host.querySelector<HTMLElement>(`[data-label="${name}"]`)?.textContent?.trim() || fallback;
}

function wallButton(card: SiteCard, base: URL, onSelect: () => void): HTMLButtonElement {
  const button = document.createElement('button');
  button.type = 'button';
  button.className = 'contrib-person';
  const img = document.createElement('img');
  img.alt = '';
  img.width = 180;
  img.height = 252;
  if (card.svg) img.src = new URL(card.svg, base).href;
  const caption = document.createElement('span');
  caption.textContent = `${card.displayName} (@${card.login})`;
  button.append(img, caption);
  button.addEventListener('click', onSelect);
  return button;
}

function detailView(host: HTMLElement, card: SiteCard, base: URL): DocumentFragment {
  const fragment = document.createDocumentFragment();
  const img = document.createElement('img');
  img.className = 'contrib-detail-card';
  img.width = 375;
  img.height = 525;
  img.alt = `${card.displayName} (@${card.login})`;
  if (card.svg) img.src = new URL(card.svg, base).href;
  const actions = document.createElement('div');
  actions.className = 'contrib-actions';
  const svgButton = button(label(host, 'svg', 'Download SVG'), () => void downloadSvg(card, base));
  const pngButton = button(label(host, 'png', 'Download PNG'), () => void downloadPng(card, base));
  actions.append(svgButton, pngButton);
  fragment.append(img, actions);
  return fragment;
}

function button(text: string, onClick: () => void): HTMLButtonElement {
  const element = document.createElement('button');
  element.type = 'button';
  element.className = 'btn btn-ghost';
  element.textContent = text;
  element.addEventListener('click', onClick);
  return element;
}

async function downloadSvg(card: SiteCard, base: URL): Promise<void> {
  if (!card.svg) return;
  const response = await fetch(new URL(card.svg, base));
  const blob = new Blob([await response.text()], { type: 'image/svg+xml;charset=utf-8' });
  saveBlob(blob, fileName(card, 'svg'));
}

async function downloadPng(card: SiteCard, base: URL): Promise<void> {
  const svg = card.svg
    ? await (await fetch(new URL(card.svg, base))).text()
    : renderCardSvg(card, { avatarHref: card.avatarUrl, standalone: true });
  const png = await rasterizeSvgToPng(svg, CARD_SHARE_WIDTH, CARD_SHARE_HEIGHT);
  saveBlob(png, fileName(card, 'png'));
}

export function fileName(
  card: Pick<PublishedCard, 'serial' | 'login'>,
  ext: 'svg' | 'png',
): string {
  const serial = card.serial.replace('#', '');
  return `${serial}-${card.login}.${ext}`;
}

function saveBlob(blob: Blob, name: string): void {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = name;
  link.click();
  URL.revokeObjectURL(url);
}
