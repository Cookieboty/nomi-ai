import { aggregateContributions } from './aggregate';
import { isBot } from './bots';
import { codeownersRootLogins } from './codeowners';
import editionJson from './edition.json' with { type: 'json' };
import { fetchContributions } from './github/client';
import { issueEdition, formatSerial, resolveRole, sinceLabel } from './issue';
import { assignRarities, percentileOf } from './rarity';
import { impactScore } from './score';
import { rasterizeSvgToPng } from './svg/rasterize';
import { initials, renderCardSvg, safeAvatarHref } from './svg/render';
import {
  CARD_HEIGHT,
  CARD_REPO,
  CARD_SHARE_HEIGHT,
  CARD_SHARE_WIDTH,
  CARD_SLOGAN,
  CARD_WIDTH,
  RARITY_LABEL,
  type CardEdition,
  type CardRole,
  type PublishedCard,
  type Rarity,
} from './types';

export { aggregateContributions, isBot, codeownersRootLogins };
export { fetchContributions };
export { issueEdition, formatSerial, resolveRole, sinceLabel };
export { assignRarities, percentileOf, impactScore };
export { rasterizeSvgToPng, initials, renderCardSvg, safeAvatarHref };
export {
  CARD_HEIGHT,
  CARD_REPO,
  CARD_SHARE_HEIGHT,
  CARD_SHARE_WIDTH,
  CARD_SLOGAN,
  CARD_WIDTH,
  RARITY_LABEL,
};
export type { CardEdition, CardRole, PublishedCard, Rarity };

function isEdition(value: unknown): value is CardEdition {
  if (!value || typeof value !== 'object') return false;
  const edition = value as CardEdition;
  return edition.repo === CARD_REPO && Array.isArray(edition.cards);
}

export const bundledEdition: CardEdition = isEdition(editionJson)
  ? editionJson
  : {
      repo: CARD_REPO,
      editionYear: 2026,
      generatedAt: '2026-12-05T00:00:00.000Z',
      permissions: 'unavailable',
      cards: [],
    };
