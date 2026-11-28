/**
 * 手机控制面（docs/design/mobile-control-plane.md）设置页的客户端：`mobileCp.*` 过程 + `mobileCp.changed` 事件。
 *
 * - 状态里没有口令：`MobileCpState` 只有开关、监听地址、进行中配对剩几秒、已配对的手机（名字与日期）；
 * - 配对链接是口令：`pairingLink()` 的结果只在这一次返回里出现（连同内核编码好的二维码 data URL），
 *   这里原样交给调用方，不缓存、不写日志、不进错误消息；
 * - 过期按本地 `expiresIn` 倒数（`pairingClock` / `pairingLeft`）：到点后界面丢掉二维码与链接，
 *   不会继续显示一条可能已经失效的口令。
 */
import { api } from './api';

/** = 契约 `MobileCpState`（packages/contract/src/app/shell/schemas.ts） */
export interface MobileCpDevice {
  id: string;
  name: string;
  /** 毫秒时间戳 */
  createdAt: number;
  /** 毫秒时间戳（0 = 还没连过） */
  lastSeenAt: number;
}

export interface MobileCpState {
  /** 「允许手机连接」；关 = 只听 127.0.0.1 */
  enabled: boolean;
  listening: boolean;
  /** 关着时是 127.0.0.1:<端口>；没在监听为空 */
  address: string;
  /** 本机局域网 IPv4（关着时为空） */
  lanAddresses: string[];
  pairingOpen: boolean;
  /** 进行中的配对还剩几秒 */
  pairingSecs: number;
  devices: MobileCpDevice[];
}

/** 配对链接（口令）与它的二维码；`qrDataUrl` 是内核编码好的 data URL，直接当 `<img src>` 用 */
export interface MobileCpPairingLink {
  url: string;
  expiresIn: number;
  qrDataUrl?: string;
}

/** 本地的到点时刻与剩余秒数（`deadline` 是 `Date.now()` 毫秒）；只按到点时刻读秒时可以不带 `left` */
export interface PairingClock {
  deadline: number;
  left?: number;
}

export const mobileCpClient = {
  state: (): Promise<MobileCpState> => api.mobileCp.state() as Promise<MobileCpState>,
  setAllowPhone: (allow: boolean): Promise<MobileCpState> =>
    api.mobileCp.setAllowPhone({ allow }) as Promise<MobileCpState>,
  pairingLink: (): Promise<MobileCpPairingLink> =>
    api.mobileCp.pairingLink() as Promise<MobileCpPairingLink>,
  cancelPairing: (): Promise<MobileCpState> =>
    api.mobileCp.cancelPairing() as Promise<MobileCpState>,
  revokeDevice: (id: string): Promise<MobileCpState> =>
    api.mobileCp.revokeDevice({ id }) as Promise<MobileCpState>,
  onChanged: (fn: (s: MobileCpState) => void): (() => void) =>
    api.on('mobileCp.changed', (s) => fn(s as MobileCpState)),
};

/** 生成配对链接之后本地的到点时刻 */
export function pairingClock(expiresIn: number, now = Date.now()): PairingClock {
  const secs = Number.isFinite(expiresIn) ? Math.max(0, Math.floor(expiresIn)) : 0;
  return { deadline: now + secs * 1000, left: secs };
}

/** 按本地时钟推进：剩余秒数（0 = 已过期） */
export function pairingLeft(clock: PairingClock, now = Date.now()): number {
  return Math.max(0, Math.ceil((clock.deadline - now) / 1000));
}
