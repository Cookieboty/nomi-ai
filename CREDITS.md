# Credits

## Nomi image theme preset

- **Bundled background** (`apps/desktop-go/assets/backgrounds/nomi-preset.jpg`) — supplied by the user and confirmed as free material on 2026-10-26. The original source, author and exact licence were not supplied; recorded as `LicenseRef-UserProvided-Free`, not MIT or CC0. Inclusion does not resolve the existing release licence gate.

## Nomi·诺米 brand & mascot

- **Brand board, mascot artwork (the Rive character and its static SVG image), logo concept** — owner-provided, AI-generated, licensed by project owner (Cookieboty) for use in this repository under the MIT licence.
- **Onboarding illustrations** (`characters/nomi/onboarding/*.webp`: welcome, profile, provider, privacy) — AI-generated scene art requested by the project owner (Cookieboty) for the first-run guide and licensed by the project owner under the MIT licence. Updated in v2.0.4: welcome / profile / provider were regenerated using the official reference art (`docs/brand/reference/nomi-closeup.png`, `nomi-clean-halfbody.jpg`) as the character reference so Nomi's face, hair and accessories stay consistent across all steps. The hands are shown purely through per-step CSS sizing and bottom alignment, with no redraw. Because the original art clips the top of Nomi's hair at the frame edge, the app webps (960×800, lossless) add 260px of plain background above each image and extend only the missing hair crown (≈11–26px) by deterministically projecting the original top-row hair pixels onto a contour-matched dome; every pixel of the original image is kept byte-identical below the extension. A dedicated privacy illustration (Nomi holding a glowing lock shield) was generated for step 4 using the welcome / profile / provider art as reference. They are decorative only and are **not** brand master art; the brand artwork is unchanged — see [docs/BRAND.md](docs/BRAND.md#9-品牌锁).
- **Vector logo / app icons / tray icons** (`docs/brand/*.svg`, `apps/desktop-go/assets/`) — recreated as vectors from the brand board by Nomi-ai contributors; same terms.

## Code references

- **[Tabler Icons](https://github.com/tabler/tabler-icons)** 3.52.0 — MIT licence, © 2020–2026 Paweł Kuna. Interface icons use static named imports, and the standalone island embeds only its required SVG paths.
- **[LobeHub Icons](https://github.com/lobehub/lobe-icons)** (`@lobehub/icons-static-svg` 1.102.0) — MIT licence, © 2023 LobeHub. Only the provider and Agent product SVGs used by the app are checked in; brand marks remain trademarks of their respective owners. Regenerate the selected assets with `scripts/icons/update-brands.mjs`.

- **[magpie](https://github.com/yetone/magpie)** by yetone — MIT licence (© 2026 yetone).
  - Unified gateway (`apps/desktop-go/internal/gateway/`): design reference for reasoning-effort fitting (`fitLevel`), passing sealed reasoning back unchanged (`SealedBy`), tool-call ids and pairing, and text tool calls; the fixed effort↔budget table in `apps/desktop-electron/internal/gateway/src/intent.ts` (4096 / 10000 / 24000 / 32000 and the 4096 / 12000 / 24000 thresholds) uses magpie's values (`internal/gateway/ir.go` `budgetOf` / `effortOfBudget`).
  - Privacy mode (`apps/desktop-go/internal/gateway/privacy/`): design reference for secret masking from `internal/redact`, `internal/masking`, `internal/gwmw` and `LESSONS.md` — `{{KIND_xxxxxxxx}}` placeholders keyed by HMAC-SHA256, restoring them in streamed responses, masking already-seen values, skip rules, and refusing to send when masking fails, plus shape-preserving fake keys. The code is an independent TypeScript implementation, **except** several built-in secret-detection regexes in `apps/desktop-go/internal/gateway/privacy/rules.go` (private key block, `sk-…`, relay `xx_sk_…`, GitHub / GitLab tokens, `AIza…`, `AKIA/ASIA…`, Slack `xox…`, JWT, `scheme://user:pass@`), which are ported from magpie `internal/redact/redact.go`. magpie's copyright notice and MIT licence text are reproduced in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md#magpie).

## Visual & UI Design Inspiration (Clean-Room Independent Implementation)

The prism-faceted theme tokens, multi-tone optical accents, context vial gauge, and stepped effort/context sliders are independently designed and implemented on top of our own CSS token architecture (`@nomi-ai/ui`, MIT), with zero third-party code or visual assets copied. Design inspiration credits go to:

- **[RMvdesi/obsidian-prism](https://github.com/RMvdesi/obsidian-prism)** (`GPL-3.0-only`) — Obsidian Dark / Warm Charcoal / Daylight Crystal / Warm Alabaster theme philosophy, multi-tone optical accents, shallow-water context vial physics, damped-spring choreography, prism rim highlights, 0fps semantic aura, and subtle streaming fade-in concepts.
- **[RMvdesi/prism-periodic-console](https://github.com/RMvdesi/prism-periodic-console)** (`All Rights Reserved`; not an open-source license) — Periodic-table-inspired console layout and keycap micro-interaction visual language. Credited as design inspiration only; no code, shaders, or assets were copied from that repository.
- **[0DNANCY/agy-claude-style](https://github.com/0DNANCY/agy-claude-style)** (`MIT License`) — Base optical palette structure and damped-spring choreography visual inspiration.
- **[ATtacK030130/antigrative-dashboard](https://github.com/ATtacK030130/antigrative-dashboard)** (`MIT License`) — Real-time cache hit rate, dual-window quota telemetry, and context usage pool breakdown concepts.
- **[Nwflower/dsh-claude-style](https://github.com/Nwflower/dsh-claude-style)** (`MIT` for the plugin/workbench code, with additional non-MIT components: Sodium is PolyForm Shield 1.0.0, and bundled Anthropic fonts/artwork remain proprietary; GitHub SPDX `NOASSERTION`) — Minimalist workbench typography, composer bezel proportions, and warm alabaster surface palette ideas.
- **[Microqian2th/dsh-codex-effort-slider](https://github.com/Microqian2th/dsh-codex-effort-slider)** (`MIT License`) — Starfield-recessed track and damped snapping stop mechanics for segmented effort sliders.
- **[LLYSH-HANNARI/antigravity-Codex-Claude-effort-slider](https://github.com/LLYSH-HANNARI/antigravity-Codex-Claude-effort-slider)** (`MIT License`) — Optical capsule slider geometry, faceted crystal auto-lock bar, and luminous nebula orb visual concept.
- **[mobius/dsh-performance-slider](https://github.com/mobius/dsh-performance-slider)** (`MIT License`) — Performance/reasoning tier capsule bezel proportions and instant hover/drag feedback metaphors.

Third-party assets and their licences are listed in [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md) and enforced by `assets-licenses.json` (`node scripts/check-licenses.mjs`).
