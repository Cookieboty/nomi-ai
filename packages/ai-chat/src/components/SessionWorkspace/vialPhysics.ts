/**
 * 24 节点 1D 浅水波（Shallow-Water）物理引擎与 SVG 波浪路径构建器（clean-room 独立实现）：
 * - 离散为 24 个自由液面节点，采用耦合波动-阻尼弹簧方程与玻璃壁反射边界；
 * - 支持开盖倾注晃动、液位变化自动荡漾、指针划过/点击实时激发水花涟漪、双层前后波浪、
 *   水下焦散（Caustics）折射光带与随波起伏上浮消散的微气泡；
 * - 供 rAF 直接操作 SVG 属性与 0fps 休眠守卫使用，零 React 重渲染开销。
 */

export const VIAL_NODE_COUNT = 24;
export const VIAL_BUBBLE_COUNT = 16;

export interface VialGeometryOpts {
  x: number;
  width: number;
  topY: number;
  bottomY: number;
}

export interface VialBubbleSnapshot {
  cx: number;
  cy: number;
  r: number;
  opacity: number;
}

interface InternalBubble {
  baseX: number;
  y: number;
  r: number;
  baseOpacity: number;
  vy: number;
  phase: number;
  amp: number;
}

const clamp = (v: number, min: number, max: number): number => (v < min ? min : v > max ? max : v);

function traceSmoothCurve(xs: readonly number[], ys: readonly number[], reverse = false): string {
  const n = xs.length;
  if (n === 0) return '';
  if (n === 1) return `${xs[0]!.toFixed(2)} ${ys[0]!.toFixed(2)}`;
  const parts: string[] = [];
  if (!reverse) {
    for (let i = 0; i < n - 1; i++) {
      const mx = ((xs[i]! + xs[i + 1]!) * 0.5).toFixed(2);
      const my = ((ys[i]! + ys[i + 1]!) * 0.5).toFixed(2);
      parts.push(`Q ${xs[i]!.toFixed(2)} ${ys[i]!.toFixed(2)} ${mx} ${my}`);
    }
    parts.push(`L ${xs[n - 1]!.toFixed(2)} ${ys[n - 1]!.toFixed(2)}`);
  } else {
    for (let i = n - 1; i > 0; i--) {
      const mx = ((xs[i]! + xs[i - 1]!) * 0.5).toFixed(2);
      const my = ((ys[i]! + ys[i - 1]!) * 0.5).toFixed(2);
      parts.push(`Q ${xs[i]!.toFixed(2)} ${ys[i]!.toFixed(2)} ${mx} ${my}`);
    }
    parts.push(`L ${xs[0]!.toFixed(2)} ${ys[0]!.toFixed(2)}`);
  }
  return parts.join(' ');
}

function buildXs(count: number, x: number, width: number): number[] {
  const n = Math.max(2, count);
  const xs = new Array<number>(n);
  const step = width / (n - 1);
  for (let i = 0; i < n; i++) xs[i] = x + i * step;
  return xs;
}

/** 构造前层动态液面裁剪/填充闭合 SVG 路径 */
export function buildWaveFillPath(
  surfaceYs: readonly number[],
  x: number,
  width: number,
  bottomY: number,
): string {
  if (surfaceYs.length === 0) return '';
  const xs = buildXs(surfaceYs.length, x, width);
  const last = surfaceYs.length - 1;
  return [
    `M ${x.toFixed(2)} ${bottomY.toFixed(2)}`,
    `L ${x.toFixed(2)} ${surfaceYs[0]!.toFixed(2)}`,
    traceSmoothCurve(xs, surfaceYs),
    `L ${(x + width).toFixed(2)} ${bottomY.toFixed(2)}`,
    `L ${xs[last]!.toFixed(2)} ${bottomY.toFixed(2)}`,
    'Z',
  ].join(' ');
}

/** 构造后景景深镜像反相水波路径 */
export function buildBackWavePath(
  surfaceYs: readonly number[],
  x: number,
  width: number,
  bottomY: number,
  phaseYOffset = -1.6,
): string {
  const n = surfaceYs.length;
  if (n === 0) return '';
  let sum = 0;
  for (let i = 0; i < n; i++) sum += surfaceYs[i]!;
  const meanY = sum / n;
  const backYs = new Array<number>(n);
  for (let i = 0; i < n; i++) {
    const mirror = surfaceYs[n - 1 - i]!;
    const inverted = meanY - (mirror - meanY) * 0.65 + phaseYOffset;
    backYs[i] = Math.min(bottomY - 1, inverted);
  }
  return buildWaveFillPath(backYs, x, width, bottomY);
}

/** 构造贴合前景波浪顶线的弯月高光丝带路径 */
export function buildMeniscusCrestPath(
  surfaceYs: readonly number[],
  x: number,
  width: number,
): string {
  if (surfaceYs.length === 0) return '';
  const xs = buildXs(surfaceYs.length, x, width);
  return `M ${x.toFixed(2)} ${surfaceYs[0]!.toFixed(2)} ${traceSmoothCurve(xs, surfaceYs)}`;
}

/** 构造随波峰折射移动的半透明水下焦散光带路径 */
export function buildCausticPath(
  surfaceYs: readonly number[],
  x: number,
  width: number,
  bottomY: number,
  depthOffset: number,
  phaseBias: number,
): string {
  const n = surfaceYs.length;
  if (n === 0) return '';
  const xs = buildXs(n, x, width);
  const topEdge = new Array<number>(n);
  const botEdge = new Array<number>(n);
  for (let i = 0; i < n; i++) {
    const u = i / Math.max(1, n - 1);
    const waveMod = Math.sin(u * Math.PI * 2 + phaseBias) * 1.1;
    const ty = Math.min(bottomY - 3, surfaceYs[i]! + depthOffset + waveMod);
    const thickness = Math.max(0.8, 2.5 + 0.9 * Math.cos(u * Math.PI * 3 - phaseBias));
    topEdge[i] = ty;
    botEdge[i] = Math.min(bottomY - 1.2, ty + thickness);
  }
  return [
    `M ${xs[0]!.toFixed(2)} ${topEdge[0]!.toFixed(2)}`,
    traceSmoothCurve(xs, topEdge),
    `L ${xs[n - 1]!.toFixed(2)} ${botEdge[n - 1]!.toFixed(2)}`,
    traceSmoothCurve(xs, botEdge, true),
    'Z',
  ].join(' ');
}

export interface ShallowWaterSim {
  readonly heights: Float64Array;
  readonly velocities: Float64Array;
  getBaseY(): number;
  getTime(): number;
  setTargetBaseY(nextY: number): void;
  splash(normX: number, impulse: number, radius?: number): void;
  pourImpulse(strength?: number): void;
  step(dtSeconds: number, ambientScale?: number): void;
  energy(): number;
  getFrontSurfaceY(index: number, ambientScale?: number): number;
  getSurfaceYs(ambientScale?: number): number[];
  getBubbles(ambientScale?: number): VialBubbleSnapshot[];
}

/** 创建 24 节点 1D 浅水波物理仿真实例 */
export function createShallowWaterSim(
  initialBaseY: number,
  opts: VialGeometryOpts,
): ShallowWaterSim {
  const { x, width, topY, bottomY } = opts;
  const heights = new Float64Array(VIAL_NODE_COUNT);
  const velocities = new Float64Array(VIAL_NODE_COUNT);
  let baseY = clamp(initialBaseY, topY, bottomY);
  let targetBaseY = baseY;
  let baseVel = 0;
  let simTime = 0;

  // 确定性分布 16 颗微气泡，避免挂载闪跳
  const spanY = Math.max(12, bottomY - baseY);
  const bubbles: InternalBubble[] = Array.from({ length: VIAL_BUBBLE_COUNT }, (_, i) => {
    const t = (i + 0.5) / VIAL_BUBBLE_COUNT;
    const pseudo = Math.abs(Math.sin((i + 1) * 12.9898) * 43758.5453) % 1;
    const baseX = x + 3.5 + ((i * 7 + pseudo * 5) % Math.max(4, width - 7));
    return {
      baseX,
      y: bottomY - 2 - t * Math.min(spanY - 3, Math.max(8, bottomY - topY - 8)),
      r: 0.72 + (i % 4) * 0.19,
      baseOpacity: 0.44 + (i % 3) * 0.16,
      vy: 9 + (i % 5) * 2.4 + pseudo * 2.5,
      phase: i * 1.15,
      amp: 0.55 + (i % 3) * 0.25,
    };
  });

  const sampleFrontSurfaceY = (index: number, ambientScale = 1): number => {
    const i = clamp(index, 0, VIAL_NODE_COUNT - 1);
    const ambient =
      ambientScale *
      (0.58 * Math.sin(simTime * 2.1 + i * 0.38) + 0.28 * Math.sin(simTime * 3.7 - i * 0.65));
    return clamp(baseY + heights[i]! + ambient, topY + 2, bottomY - 1.5);
  };

  const splash = (normX: number, impulse: number, radius = 3.2): void => {
    const center = clamp(normX, 0, 1) * (VIAL_NODE_COUNT - 1);
    const sigma = Math.max(0.8, radius);
    const invTwoSigSq = 1 / (2 * sigma * sigma);
    for (let i = 0; i < VIAL_NODE_COUNT; i++) {
      const d = i - center;
      const w = Math.exp(-d * d * invTwoSigSq);
      if (w > 0.01) {
        velocities[i] = clamp(velocities[i]! + impulse * w, -140, 140);
      }
    }
  };

  const pourImpulse = (strength = 1): void => {
    splash(0.28, 16 * strength, 3.6);
    splash(0.74, -12 * strength, 3.6);
  };

  const setTargetBaseY = (nextY: number): void => {
    const clamped = clamp(nextY, topY, bottomY);
    const delta = clamped - targetBaseY;
    targetBaseY = clamped;
    if (Math.abs(delta) > 0.6) {
      splash(0.36, clamp(delta * 0.85, -20, 20), 4.2);
    }
  };

  const step = (dtSeconds: number, ambientScale = 1): void => {
    const clampedDt = clamp(dtSeconds, 0, 0.05);
    if (clampedDt <= 0) return;
    simTime += clampedDt;
    const substeps = 2;
    const subDt = clampedDt / substeps;

    for (let s = 0; s < substeps; s++) {
      const baseAccel = 36 * (targetBaseY - baseY) - 9.5 * baseVel;
      baseVel += baseAccel * subDt;
      baseY = clamp(baseY + baseVel * subDt, topY, bottomY);

      for (let i = 0; i < VIAL_NODE_COUNT; i++) {
        const left = i > 0 ? heights[i - 1]! : heights[0]!;
        const right = i < VIAL_NODE_COUNT - 1 ? heights[i + 1]! : heights[VIAL_NODE_COUNT - 1]!;
        const h = heights[i]!;
        const v = velocities[i]!;
        const acc = -18 * h + 115 * (left + right - 2 * h) - 2.35 * v;
        velocities[i] = clamp(v + acc * subDt, -160, 160);
      }
      for (let i = 0; i < VIAL_NODE_COUNT; i++) {
        heights[i] = clamp(heights[i]! + velocities[i]! * subDt, -6.5, 6.5);
      }
    }

    // 气泡随实时液面起伏上浮并在液面处柔和消散、管底重生
    for (let i = 0; i < bubbles.length; i++) {
      const b = bubbles[i]!;
      b.y -= b.vy * clampedDt;
      const normX = clamp((b.baseX - x) / Math.max(1, width), 0, 1);
      const nodeIdx = Math.round(normX * (VIAL_NODE_COUNT - 1));
      const surfY = sampleFrontSurfaceY(nodeIdx, ambientScale);
      if (b.y <= surfY + 1.5 || b.y > bottomY - 1) {
        const usableH = Math.max(0, bottomY - surfY);
        if (usableH > 4) {
          b.y = bottomY - 2.2 - ((i * 1.9) % Math.min(6, usableH * 0.35));
        } else {
          b.y = bottomY - 1.5;
        }
      }
    }
  };

  const energy = (): number => {
    let e = Math.abs(targetBaseY - baseY) + Math.abs(baseVel) * 0.24;
    for (let i = 0; i < VIAL_NODE_COUNT; i++) {
      e += Math.abs(heights[i]!) + Math.abs(velocities[i]!) * 0.24;
    }
    return e;
  };

  const getSurfaceYs = (ambientScale = 1): number[] => {
    const out = new Array<number>(VIAL_NODE_COUNT);
    for (let i = 0; i < VIAL_NODE_COUNT; i++) {
      out[i] = sampleFrontSurfaceY(i, ambientScale);
    }
    return out;
  };

  const getBubbles = (ambientScale = 1): VialBubbleSnapshot[] => {
    if (baseY >= bottomY - 2) {
      return bubbles.map((b) => ({ cx: b.baseX, cy: b.y, r: b.r, opacity: 0 }));
    }
    return bubbles.map((b) => {
      const cx = clamp(
        b.baseX + Math.sin(simTime * 2.4 + b.phase) * b.amp,
        x + 2.2,
        x + width - 2.2,
      );
      const normX = clamp((cx - x) / Math.max(1, width), 0, 1);
      const surfY = sampleFrontSurfaceY(Math.round(normX * (VIAL_NODE_COUNT - 1)), ambientScale);
      const distTop = b.y - surfY;
      if (distTop <= 1.2) {
        return { cx, cy: b.y, r: b.r, opacity: 0 };
      }
      const fade = distTop < 7 ? clamp((distTop - 1.2) / 5.8, 0, 1) : 1;
      return { cx, cy: b.y, r: b.r, opacity: Number((b.baseOpacity * fade).toFixed(3)) };
    });
  };

  return {
    heights,
    velocities,
    getBaseY: () => baseY,
    getTime: () => simTime,
    setTargetBaseY,
    splash,
    pourImpulse,
    step,
    energy,
    getFrontSurfaceY: sampleFrontSurfaceY,
    getSurfaceYs,
    getBubbles,
  };
}
