/**
 * Popups open instantly: no fade / pop / slide animation on modal overlays, dialogs, dropdown
 * menus, toasts, the onboarding overlay or the mascot toolbar panel (owner preference; animation
 * on popups costs a frame and reads as "sticky" in this shell).
 *
 * Backdrop blur is still banned on modal overlays and dialogs (a blurred overlay over the
 * scrolling chat re-composites every frame). Toasts and dropdown menus are allowed to carry the
 * shared glass: they float above the app rather than dimming a scrolling area, and the owner's
 * four-piece glass standard (45% surface + --cd-overlay-blur + 1px border + shadow) covers them.
 */
import { readFileSync } from 'node:fs';
import { join } from 'node:path';

import { describe, expect, it } from 'vitest';

const root = join(__dirname, '..', '..');
const css = (p: string) => readFileSync(join(root, p), 'utf8').replace(/\/\*[\s\S]*?\*\//g, '');

/** Declarations of every rule whose selector list contains exactly `selector`. */
function rulesFor(source: string, selector: string): string[] {
  const out: string[] = [];
  const re = /([^{}]+)\{([^{}]*)\}/g;
  for (let m = re.exec(source); m; m = re.exec(source)) {
    const sels = m[1]!.split(',').map((s) => s.trim());
    if (sels.includes(selector)) out.push(m[2]!);
  }
  return out;
}

const CASES: Array<[file: string, selectors: string[]]> = [
  ['packages/ui/src/styles/base.css', ['.cd-modal-overlay', '.cd-modal']],
  ['packages/ai-chat/src/components/Onboarding/index.module.css', ['.overlay', '.step']],
  ['packages/renderer/src/components/ToolBar/style.module.css', ['.panel']],
];

describe('popups have no open animation or backdrop blur', () => {
  for (const [file, selectors] of CASES) {
    for (const sel of selectors) {
      it(`${file} ${sel}`, () => {
        const rules = rulesFor(css(file), sel);
        expect(rules.length).toBeGreaterThan(0);
        for (const body of rules) {
          expect(body).not.toMatch(/(^|[;\s])animation\s*:(?!\s*none)/);
          expect(body).not.toMatch(/backdrop-filter\s*:(?!\s*none)/);
        }
      });
    }
  }

  it('the modal overlay keeps a translucent (not transparent) backdrop', () => {
    const [overlay] = rulesFor(css('packages/ui/src/styles/base.css'), '.cd-modal-overlay');
    expect(overlay).toMatch(/background:\s*var\(--cd-color-overlay\)/);
    for (const m of css('packages/ui/src/tokens.css').matchAll(
      /--cd-color-overlay:\s*rgba\([^)]*,\s*([\d.]+)\)/g,
    ))
      expect(Number(m[1])).toBeGreaterThanOrEqual(0.3);
  });
});
