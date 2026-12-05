import { CARD_SHARE_HEIGHT, CARD_SHARE_WIDTH } from '../types';

/**
 * 把卡面 SVG 画成分享用 PNG。浏览器（应用与官网）走这条；
 * 样本图在 Node 里用 resvg，见 cli.ts。
 */
export async function rasterizeSvgToPng(
  svg: string,
  width = CARD_SHARE_WIDTH,
  height = CARD_SHARE_HEIGHT,
): Promise<Blob> {
  const blob = new Blob([svg], { type: 'image/svg+xml;charset=utf-8' });
  const url = URL.createObjectURL(blob);
  try {
    const image = new Image();
    image.decoding = 'sync';
    await new Promise<void>((resolve, reject) => {
      image.onload = () => resolve();
      image.onerror = () => reject(new Error('Could not draw the card.'));
      image.src = url;
    });
    const canvas = document.createElement('canvas');
    canvas.width = width;
    canvas.height = height;
    const context = canvas.getContext('2d');
    if (!context) throw new Error('Could not draw the card.');
    context.drawImage(image, 0, 0, width, height);
    const png = await new Promise<Blob | null>((resolve) => {
      canvas.toBlob((result) => resolve(result), 'image/png');
    });
    if (!png) throw new Error('Could not draw the card.');
    return png;
  } finally {
    URL.revokeObjectURL(url);
  }
}
