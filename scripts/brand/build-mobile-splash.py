#!/usr/bin/env python3
"""
Build the phone launch-splash character still from official brand art.

Source: docs/brand/reference/nomi-clean-halfbody.jpg (official half-body still).
This script does not redraw, recolor, or re-outfit the character. It only:

  * punches the near-white backdrop to alpha (edge-connected flood fill)
  * un-composites the original light fringe so the cutout works on cream or ink
  * trims side whitespace, keeping the official half-body pose and the full head
  * applies a soft fade at the bottom
  * writes a reasonably sized WebP to apps/mobile/assets/brand/nomi-halfbody.webp

The in-tree Rive scene and SVG mother are remote stubs; the splash must not
depend on a network download.

Usage: python3 scripts/brand/build-mobile-splash.py
"""
from __future__ import annotations

from collections import deque
from pathlib import Path

import numpy as np
from PIL import Image, ImageFilter

ROOT = Path(__file__).resolve().parents[2]
SRC = ROOT / 'docs' / 'brand' / 'reference' / 'nomi-clean-halfbody.jpg'
OUT = ROOT / 'apps' / 'mobile' / 'assets' / 'brand' / 'nomi-halfbody.webp'

# Near-white plate of the official JPEG (sampled from the corners).
BG = np.array([254.0, 253.0, 251.0], dtype=np.float32)
T_HARD = 16.0
T_SOFT = 36.0
TARGET_H = 880
BOTTOM_FADE = 0.18
SIDE_PAD = 16


def _flood(is_seed: np.ndarray) -> np.ndarray:
    h, w = is_seed.shape
    seen = np.zeros((h, w), dtype=bool)
    q: deque[tuple[int, int]] = deque()

    def seed(y: int, x: int) -> None:
        if is_seed[y, x] and not seen[y, x]:
            seen[y, x] = True
            q.append((x, y))

    for x in range(w):
        seed(0, x)
        seed(h - 1, x)
    for y in range(h):
        seed(y, 0)
        seed(y, w - 1)
    while q:
        x, y = q.popleft()
        for dx, dy in ((1, 0), (-1, 0), (0, 1), (0, -1)):
            nx, ny = x + dx, y + dy
            if 0 <= nx < w and 0 <= ny < h and not seen[ny, nx] and is_seed[ny, nx]:
                seen[ny, nx] = True
                q.append((nx, ny))
    return seen


def build() -> Image.Image:
    src = Image.open(SRC).convert('RGB')
    rgb = np.asarray(src).astype(np.float32)
    h, w = rgb.shape[:2]
    dist = np.abs(rgb - BG).sum(axis=2)
    hard = _flood(dist <= T_HARD)

    alpha = np.where(hard, 0.0, 255.0)
    is_soft = dist <= T_SOFT
    q: deque[tuple[int, int]] = deque()
    soft_seen = hard.copy()
    ys, xs = np.where(hard)
    for x, y in zip(xs, ys):
        for dx, dy in ((1, 0), (-1, 0), (0, 1), (0, -1), (1, 1), (1, -1), (-1, 1), (-1, -1)):
            nx, ny = x + dx, y + dy
            if 0 <= nx < w and 0 <= ny < h and not soft_seen[ny, nx] and is_soft[ny, nx]:
                soft_seen[ny, nx] = True
                q.append((nx, ny))
    while q:
        x, y = q.popleft()
        t = float(np.clip((dist[y, x] - T_HARD) / (T_SOFT - T_HARD), 0, 1))
        t = t * t * (3 - 2 * t)
        alpha[y, x] = 255.0 * t
        for dx, dy in ((1, 0), (-1, 0), (0, 1), (0, -1)):
            nx, ny = x + dx, y + dy
            if 0 <= nx < w and 0 <= ny < h and not soft_seen[ny, nx] and is_soft[ny, nx]:
                soft_seen[ny, nx] = True
                q.append((nx, ny))

    blurred = Image.fromarray(alpha.astype(np.uint8), mode='L').filter(ImageFilter.GaussianBlur(radius=0.8))
    alpha = np.asarray(blurred).astype(np.float32)
    alpha[hard] = 0

    # Un-composite the original light plate from the anti-aliased fringe only.
    a = np.clip(alpha / 255.0, 0, 1)[..., None]
    mask = (a[..., 0] > 0.02) & (a[..., 0] < 0.98)
    uncomp = np.clip((rgb - (1.0 - a) * BG) / np.maximum(a, 1e-6), 0, 255)
    fg = rgb.copy()
    fg[mask] = uncomp[mask]

    ys, xs = np.where(alpha > 8)
    x0, x1 = max(0, int(xs.min()) - SIDE_PAD), min(w, int(xs.max()) + SIDE_PAD + 1)
    y0, y1 = max(0, int(ys.min()) - SIDE_PAD), min(h, int(ys.max()) + 1)
    rgb_c = fg[y0:y1, x0:x1]
    a_c = alpha[y0:y1, x0:x1]
    fh = a_c.shape[0]
    fade_h = int(fh * BOTTOM_FADE)
    start = fh - fade_h
    fade_t = np.clip((np.arange(fh) - start) / fade_h, 0, 1)
    fade_t = fade_t * fade_t * (3 - 2 * fade_t)
    a_c = a_c * (1.0 - fade_t)[:, None]
    out = Image.fromarray(
        np.dstack([np.clip(rgb_c, 0, 255).astype(np.uint8), np.clip(a_c, 0, 255).astype(np.uint8)]),
        'RGBA',
    )
    ratio = TARGET_H / out.size[1]
    return out.resize((int(round(out.size[0] * ratio)), TARGET_H), Image.Resampling.LANCZOS)


def main() -> None:
    if not SRC.is_file():
        raise SystemExit(f'missing official still: {SRC}')
    im = build()
    OUT.parent.mkdir(parents=True, exist_ok=True)
    im.save(OUT, 'WEBP', lossless=False, quality=90, method=6)
    print(f'wrote {OUT} {im.size[0]}x{im.size[1]} {OUT.stat().st_size} bytes')


if __name__ == '__main__':
    main()
