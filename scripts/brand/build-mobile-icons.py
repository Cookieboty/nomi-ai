#!/usr/bin/env python3
"""
手机 App（apps/mobile）的图标与品牌矢量，全部由仓库正式品牌资源生成：

- lib/ui/brand_svgs.dart       Nomi 标（墨色 / 奶油色）、字标，以及 Agent 图标 SVG 字符串。
                               Agent 图标取自 packages/ui/src/brand/icons.ts（@lobehub/icons-static-svg，MIT），
                               与桌面端同一套，映射见 packages/ui/src/brand/endpointGlyphs.ts。
- iOS AppIcon.appiconset       默认变体 B · ink：满版不透明方图（无圆角、无 alpha，系统自己切形状）；
                               ≤58px 用 flat-small 的加粗图形。
- Android                      adaptive icon（背景 = ink 渐变，前景 = N + 星，整个图形落在 66dp 安全圆内）、
                               mipmap-anydpi-v26/ic_launcher(_round).xml，以及各密度的传统 ic_launcher / _round。
- 启动画面                      Android launch_background（官方奶油底 #FCEFE1 / 墨色底 #33291F + N 标）、Android 12+ 闪屏底色与图标、
                               iOS LaunchImage（浅 / 深两套）与 LaunchBackground 颜色。与 Flutter 启动动画首帧对齐。
- 预览（可选第二个参数）          v3c-icon-ios-1024.png、v3c-icon-ios-sizes.png、v3c-icon-android-adaptive.png。

依赖：Pillow + headless Chrome / Chromium（CHROME 环境变量或 PATH）。
用法：python3 scripts/brand/build-mobile-icons.py [预览输出目录]
"""
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

from PIL import Image, ImageDraw, ImageFilter

ROOT = Path(__file__).resolve().parents[2]
BRAND = ROOT / 'docs' / 'brand'
VARIANTS = BRAND / 'icon-variants'
ICONS_TS = ROOT / 'packages' / 'ui' / 'src' / 'brand' / 'icons.ts'
APP = ROOT / 'apps' / 'mobile'
RES = APP / 'android' / 'app' / 'src' / 'main' / 'res'
XC = APP / 'ios' / 'Runner' / 'Assets.xcassets'
PREVIEW = Path(sys.argv[1]) if len(sys.argv) > 1 else None

# 品牌色（docs/BRAND.md §5 与 ink 变体）
INK_TOP, INK_BOTTOM = '#43362B', '#1F1813'
CREAM_N = '#FFF6EC'
INK_N = '#33291F'
# 官方品牌底板（docs/BRAND.md §5）。应用内主题底色仍是 #FAF9F6 / #141414，启动画面不跟主题走。
LAUNCH_LIGHT, LAUNCH_DARK = '#FCEFE1', '#33291F'

# 标在 256 画布上的外接框中心与最大半径（Chrome 栅格化实测：bbox 28,30–234,220）
MARK_CX, MARK_CY, MARK_R = 131.0, 125.0, 131.9

_tmp = Path(tempfile.mkdtemp(prefix='nomi-mobile-icons-'))


def chrome() -> str:
    for c in [os.environ.get('CHROME'), 'google-chrome', 'chromium', 'chromium-browser']:
        if c and shutil.which(c):
            return shutil.which(c)  # type: ignore[return-value]
    sys.exit('need headless Chrome/Chromium (set CHROME=...)')


_n = 0


def render(svg: str, px: int) -> Image.Image:
    """SVG 文本 → px×px RGBA（透明背景）。"""
    global _n
    _n += 1
    f = _tmp / f'i{_n}.svg'
    f.write_text(svg)
    html = _tmp / f'i{_n}.html'
    html.write_text(
        '<html><body style="margin:0;background:transparent">'
        f'<img src="{f.as_uri()}" style="width:{px}px;height:{px}px;display:block"></body></html>'
    )
    png = _tmp / f'i{_n}.png'
    size = max(px, 64)
    subprocess.run(
        [chrome(), '--headless=new', '--no-sandbox', '--disable-gpu', '--hide-scrollbars',
         '--default-background-color=00000000', '--force-device-scale-factor=1',
         f'--window-size={size},{size}', f'--screenshot={png}', html.as_uri()],
        check=True, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
    )
    return Image.open(png).convert('RGBA').crop((0, 0, px, px))


def hi(svg: str, px: int) -> Image.Image:
    """渲染到 1024 再缩小，小尺寸边缘更干净。"""
    im = render(svg, 1024)
    return im if px == 1024 else im.resize((px, px), Image.LANCZOS)


def mark_group(variant_file: str) -> str:
    """ink-flat(-small).svg 里 N + 星那一组的内部路径（不含外层 transform）。"""
    s = (VARIANTS / variant_file).read_text()
    m = re.search(r'<g transform="[^"]*">(.*)</g>', s, re.S)
    assert m, variant_file
    return m.group(1)


def mark_transform(variant_file: str) -> str:
    s = (VARIANTS / variant_file).read_text()
    return re.search(r'<g transform="([^"]*)">', s).group(1)


DEFS = f'''<defs>
<linearGradient id="bg" x1="0" y1="0" x2="0" y2="1"><stop offset="0" stop-color="{INK_TOP}"/><stop offset="1" stop-color="{INK_BOTTOM}"/></linearGradient>
<radialGradient id="sheen" cx="0.3" cy="0.12" r="0.9"><stop offset="0" stop-color="#fff" stop-opacity="0.18"/><stop offset="0.6" stop-color="#fff" stop-opacity="0"/></radialGradient>
</defs>'''


def full_bleed(variant_file: str) -> str:
    """满版方图：ink 渐变铺满 1024（无 rx），N + 星按原变体位置居中。"""
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024">{DEFS}'
            '<rect width="1024" height="1024" fill="url(#bg)"/><rect width="1024" height="1024" fill="url(#sheen)"/>'
            f'<g transform="{mark_transform(variant_file)}">{mark_group(variant_file)}</g></svg>')


def background() -> str:
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024">{DEFS}'
            '<rect width="1024" height="1024" fill="url(#bg)"/><rect width="1024" height="1024" fill="url(#sheen)"/></svg>')


def foreground(variant_file: str = 'nomi-ink-flat.svg', safe: float = 0.96) -> str:
    """adaptive 前景：108dp 画布，图形最远点落在 33dp 安全圆的 safe 倍以内。"""
    k = 1024 * (33 / 108) * safe / MARK_R
    tx, ty = 512 - MARK_CX * k, 512 - MARK_CY * k
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 1024 1024">'
            f'<g transform="translate({tx:.2f} {ty:.2f}) scale({k:.4f})">{mark_group(variant_file)}</g></svg>')


def mark_only(ink: str, pad: float = 0.0) -> str:
    """透明底的 N 标（启动画面用），ink = N 的主笔画颜色。"""
    s = (BRAND / 'nomi-mark.svg').read_text()
    body = ''.join(re.findall(r'<path[^>]*/>', s)).replace(INK_N, ink)
    k = (1 - 2 * pad) * 256 / (2 * MARK_R) * 1.0
    tx, ty = 128 - MARK_CX * k, 128 - MARK_CY * k
    return (f'<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 256 256">'
            f'<g transform="translate({tx:.2f} {ty:.2f}) scale({k:.4f})">{body}</g></svg>')


def save(im: Image.Image, path: Path, rgb: bool = False):
    path.parent.mkdir(parents=True, exist_ok=True)
    (im.convert('RGB') if rgb else im).save(path, format='PNG', optimize=True)


def circle_mask(im: Image.Image) -> Image.Image:
    s = im.size[0]
    big = Image.new('L', (s * 4, s * 4), 0)
    ImageDraw.Draw(big).ellipse((0, 0, s * 4 - 1, s * 4 - 1), fill=255)
    out = im.copy()
    out.putalpha(Image.composite(im.split()[3], Image.new('L', im.size, 0), big.resize(im.size, Image.LANCZOS)))
    return out


def rounded_mask(im: Image.Image, frac: float) -> Image.Image:
    s = im.size[0]
    big = Image.new('L', (s * 4, s * 4), 0)
    ImageDraw.Draw(big).rounded_rectangle((0, 0, s * 4 - 1, s * 4 - 1), radius=int(s * 4 * frac), fill=255)
    out = im.convert('RGBA')
    out.putalpha(big.resize(im.size, Image.LANCZOS))
    return out


# ---------------------------------------------------------------- iOS
def ios():
    d = XC / 'AppIcon.appiconset'
    contents = json.loads((d / 'Contents.json').read_text())
    big = hi(full_bleed('nomi-ink-flat.svg'), 1024)
    small_src = hi(full_bleed('nomi-ink-flat-small.svg'), 1024)
    for img in contents['images']:
        pt = float(img['size'].split('x')[0])
        px = round(pt * int(img['scale'][0]))
        src = small_src if px <= 58 else big
        save(src if px == 1024 else src.resize((px, px), Image.LANCZOS), d / img['filename'], rgb=True)
    # 启动画面：官方奶油 / 墨色底板 + 居中 N 标（96pt），与 Flutter 首帧对齐
    li = XC / 'LaunchImage.imageset'
    for f in li.glob('*.png'):
        f.unlink()
    light, dark = hi(mark_only(INK_N), 1024), hi(mark_only(CREAM_N), 1024)
    images = []
    for scale in (1, 2, 3):
        suffix = '' if scale == 1 else f'@{scale}x'
        save(light.resize((96 * scale,) * 2, Image.LANCZOS), li / f'LaunchImage{suffix}.png')
        save(dark.resize((96 * scale,) * 2, Image.LANCZOS), li / f'LaunchImageDark{suffix}.png')
        images.append({'idiom': 'universal', 'filename': f'LaunchImage{suffix}.png', 'scale': f'{scale}x'})
        images.append({'idiom': 'universal', 'filename': f'LaunchImageDark{suffix}.png', 'scale': f'{scale}x',
                       'appearances': [{'appearance': 'luminosity', 'value': 'dark'}]})
    (li / 'Contents.json').write_text(json.dumps({'images': images, 'info': {'version': 1, 'author': 'xcode'}},
                                                 indent=2) + '\n')

    def comps(hexc):
        r, g, b = (int(hexc[i:i + 2], 16) / 255 for i in (1, 3, 5))
        return {'red': f'{r:.3f}', 'green': f'{g:.3f}', 'blue': f'{b:.3f}', 'alpha': '1.000'}

    cs = XC / 'LaunchBackground.colorset'
    cs.mkdir(exist_ok=True)
    (cs / 'Contents.json').write_text(json.dumps({
        'colors': [
            {'idiom': 'universal', 'color': {'color-space': 'srgb', 'components': comps(LAUNCH_LIGHT)}},
            {'idiom': 'universal', 'appearances': [{'appearance': 'luminosity', 'value': 'dark'}],
             'color': {'color-space': 'srgb', 'components': comps(LAUNCH_DARK)}},
        ],
        'info': {'version': 1, 'author': 'xcode'},
    }, indent=2) + '\n')
    return big, small_src


# ---------------------------------------------------------------- Android
DENS = {'mdpi': 1, 'hdpi': 1.5, 'xhdpi': 2, 'xxhdpi': 3, 'xxxhdpi': 4}


def android():
    bg = hi(background(), 1024)
    fg = hi(foreground(), 1024)
    flat = hi((VARIANTS / 'nomi-ink-flat.svg').read_text(), 1024)
    flat_small = hi((VARIANTS / 'nomi-ink-flat-small.svg').read_text(), 1024)
    round_full = hi(full_bleed('nomi-ink-flat.svg'), 1024)
    round_small = hi(full_bleed('nomi-ink-flat-small.svg'), 1024)
    for name, k in DENS.items():
        d = RES / f'mipmap-{name}'
        a = round(108 * k)
        save(fg.resize((a, a), Image.LANCZOS), d / 'ic_launcher_foreground.png')
        save(bg.resize((a, a), Image.LANCZOS), d / 'ic_launcher_background.png', rgb=True)
        px = round(48 * k)
        small = px <= 72
        save((flat_small if small else flat).resize((px, px), Image.LANCZOS), d / 'ic_launcher.png')
        save(circle_mask((round_small if small else round_full).resize((px, px), Image.LANCZOS)),
             d / 'ic_launcher_round.png')
        # 启动画面上的 N 标（96dp），深色模式另一套
        m = round(96 * k)
        save(hi(mark_only(INK_N), 1024).resize((m, m), Image.LANCZOS), RES / f'drawable-{name}' / 'launch_mark.png')
        save(hi(mark_only(CREAM_N), 1024).resize((m, m), Image.LANCZOS),
             RES / f'drawable-night-{name}' / 'launch_mark.png')
    adaptive = ('<?xml version="1.0" encoding="utf-8"?>\n'
                '<!-- Generated by scripts/brand/build-mobile-icons.py (Nomi ink). -->\n'
                '<adaptive-icon xmlns:android="http://schemas.android.com/apk/res/android">\n'
                '    <background android:drawable="@mipmap/ic_launcher_background" />\n'
                '    <foreground android:drawable="@mipmap/ic_launcher_foreground" />\n'
                '</adaptive-icon>\n')
    d = RES / 'mipmap-anydpi-v26'
    d.mkdir(exist_ok=True)
    (d / 'ic_launcher.xml').write_text(adaptive)
    (d / 'ic_launcher_round.xml').write_text(adaptive)
    return bg, fg, flat, flat_small


# ---------------------------------------------------------------- Dart
def dart():
    ts = ICONS_TS.read_text()

    def brand(key):
        block = re.search(r"\n  '?" + re.escape(key) + r"'?: \{(.*?)\n  \},?", ts, re.S)
        assert block, key
        body = block.group(1)
        svg_m = re.search(r"^\s*svg:\s*'(.*?)',", body, re.M | re.S)
        mono_m = re.search(r"^\s*mono:\s*(true|false),", body, re.M)
        assert svg_m and mono_m, key
        return svg_m.group(1).replace("\\'", "'"), mono_m.group(1) == 'true'

    keys = ['claudecode', 'codex', 'codex-color', 'gemini', 'geminicli', 'grok', 'antigravity', 'deepseek', 'kimi', 'minimax']
    mark = (BRAND / 'nomi-mark.svg').read_text()
    word = (BRAND / 'nomi-wordmark.svg').read_text()
    lines = [
        '// Generated by scripts/brand/build-mobile-icons.py; do not edit.',
        '//',
        '// Nomi mark / wordmark: docs/brand (MIT, same licence as this repo).',
        '// Agent icons: packages/ui/src/brand/icons.ts, from @lobehub/icons-static-svg (MIT, Copyright (c) 2023',
        '// LobeHub), the same set the desktop app uses. Logos belong to their respective owners.',
        '',
        '/// One brand SVG; [mono] ones draw in currentColor and take the theme\'s text colour.',
        'class BrandSvg {',
        '  const BrandSvg(this.svg, {required this.mono});',
        '  final String svg;',
        '  final bool mono;',
        '}',
        '',
        '/// Agent icons by LobeHub id.',
        'const brandIcons = <String, BrandSvg>{',
    ]
    for k in keys:
        svg, mono = brand(k)
        lines.append(f"  '{k}': BrandSvg(r'''{svg}''', mono: {'true' if mono else 'false'}),")
    lines.append('};')

    def clean(s):
        s = re.sub(r'<title>.*?</title>', '', s)
        s = re.sub(r'<!--.*?-->', '', s, flags=re.S)
        return re.sub(r'\s*\n\s*', '', s)

    lines += [
        '',
        '/// The Nomi mark (ink N for light surfaces).',
        f"const nomiMarkSvg = r'''{clean(mark)}''';",
        '',
        '/// The Nomi mark with a cream N, for dark surfaces.',
        f"const nomiMarkLightSvg = r'''{clean(mark).replace(INK_N, CREAM_N)}''';",
        '',
        '/// Mark + "Nomi" wordmark (634×256), ink.',
        f"const nomiWordmarkSvg = r'''{clean(word)}''';",
        '',
        '/// Mark + wordmark for dark surfaces (cream N and letters).',
        f"const nomiWordmarkLightSvg = r'''{clean(word).replace(INK_N, CREAM_N)}''';",
        '',
    ]
    (APP / 'lib' / 'ui' / 'brand_svgs.dart').write_text('\n'.join(lines))
    if shutil.which('dart'):
        subprocess.run(['dart', 'format', '-l', '120', str(APP / 'lib' / 'ui' / 'brand_svgs.dart')], check=True,
                       stdout=subprocess.DEVNULL)


# ---------------------------------------------------------------- previews
def previews(ios_big, ios_small, bg, fg, flat, flat_small):
    PREVIEW.mkdir(parents=True, exist_ok=True)
    save(ios_big, PREVIEW / 'v3c-icon-ios-1024.png', rgb=True)

    def board(w, h, color):
        return Image.new('RGBA', (w, h), color)

    # iOS：系统圆角遮罩下的 180 / 120 / 87 / 80 / 60 / 58 / 40 / 29 px，浅 / 深两行
    sizes = [180, 120, 87, 80, 60, 58, 40, 29]
    W = sum(sizes) + 40 * (len(sizes) + 1)
    out = board(W, 2 * 260, (255, 255, 255, 255))
    for row, color in enumerate([(248, 242, 236, 255), (28, 26, 30, 255)]):
        out.paste(board(W, 260, color), (0, row * 260))
        x = 40
        for s in sizes:
            src = ios_small if s <= 58 else ios_big
            im = rounded_mask(src.resize((s, s), Image.LANCZOS), 0.2237)
            out.alpha_composite(im, (x, row * 260 + (260 - s) // 2))
            x += s + 40
    save(out, PREVIEW / 'v3c-icon-ios-sizes.png', rgb=True)

    # Android adaptive：前景 + 背景合成 108dp，取中间 72dp 可见区，套圆形 / 圆角方 / 方圆 / 水滴遮罩；
    # 再加一行传统 mipmap（48dp 各密度）与安全圆辅助线。
    full = bg.copy()
    full.alpha_composite(fg)
    vis = full.crop((int(1024 * 18 / 108), int(1024 * 18 / 108), int(1024 * 90 / 108), int(1024 * 90 / 108)))
    S = 192
    vis = vis.resize((S, S), Image.LANCZOS)

    def teardrop(im):
        s = im.size[0]
        big = Image.new('L', (s * 4, s * 4), 0)
        d = ImageDraw.Draw(big)
        r = s * 2
        d.ellipse((0, 0, s * 4 - 1, s * 4 - 1), fill=255)
        d.rectangle((r, r, s * 4 - 1, s * 4 - 1), fill=255)
        out = im.copy()
        out.putalpha(big.resize(im.size, Image.LANCZOS))
        return out

    masks = [circle_mask(vis), rounded_mask(vis, 0.30), rounded_mask(vis, 0.12), teardrop(vis)]
    guide = full.resize((S, S), Image.LANCZOS).copy()
    gd = ImageDraw.Draw(guide)
    c = S / 2
    gd.ellipse((c - S * 33 / 108, c - S * 33 / 108, c + S * 33 / 108, c + S * 33 / 108), outline=(80, 200, 120, 255),
               width=2)
    gd.rectangle((S * 18 / 108, S * 18 / 108, S * 90 / 108, S * 90 / 108), outline=(255, 255, 255, 140), width=1)
    legacy = [circle_mask(flat_small.resize((72, 72), Image.LANCZOS)), flat_small.resize((48, 48), Image.LANCZOS),
              flat.resize((96, 96), Image.LANCZOS), flat.resize((144, 144), Image.LANCZOS)]
    W = 5 * S + 6 * 40
    H = 2 * (S + 80) + 200
    out = board(W, H, (255, 255, 255, 255))
    for row, color in enumerate([(244, 236, 228, 255), (30, 30, 34, 255)]):
        out.paste(board(W, S + 80, color), (0, row * (S + 80)))
        x = 40
        for im in [guide] + masks:
            out.alpha_composite(im, (x, row * (S + 80) + 40))
            x += S + 40
    out.paste(board(W, 200, (236, 240, 244, 255)), (0, 2 * (S + 80)))
    x = 40
    for im in legacy:
        out.alpha_composite(im, (x, 2 * (S + 80) + (200 - im.size[1]) // 2))
        x += im.size[0] + 40
    save(out, PREVIEW / 'v3c-icon-android-adaptive.png', rgb=True)


def main():
    dart()
    big, small = ios()
    bg, fg, flat, flat_small = android()
    if PREVIEW:
        previews(big, small, bg, fg, flat, flat_small)
    shutil.rmtree(_tmp, ignore_errors=True)


if __name__ == '__main__':
    main()
