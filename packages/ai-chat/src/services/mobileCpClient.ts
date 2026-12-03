/**
 * 手机控制面（docs/design/mobile-control-plane.md）设置页的客户端：`mobileCp.*` 过程 + `mobileCp.changed` 事件。
 *
 * - 状态里没有口令：`MobileCpState` 只有开关、监听地址、进行中配对剩几秒、短码是否有效、待确认的手机名字、已配对的手机（名字与日期）；
 * - 配对链接 / 短码是口令：只在 `pairingLink()` / `shortCode()` 的这一次结果里出现，
 *   这里原样交给调用方，不缓存、不写日志、不进错误消息；短码本身不能授权，必须由电脑确认后才签发令牌；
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

/**
 * 可选的自托管中继（默认关；只转发端到端加密的密文，不是真相源）：设置与连接状态。
 * 没有访问口令本身、没有中继密钥。
 */
export interface MobileCpRelayState {
  enabled: boolean;
  /** 用户自己的中继地址（wss://…；空 = 没设） */
  url: string;
  /** 运营方访问口令已存进系统钥匙串 */
  hasAccessSecret: boolean;
  /** 应该连着中继的已配对手机数 */
  workers: number;
  /** 其中电脑已经连上该手机邮箱的数量 */
  online: number;
  /** 最近一次连不上的类别，没有为空 */
  lastError: string;
}

/** setRelay 的入参：`accessSecret` 不传 = 不改；空字符串 = 删掉 */
export interface MobileCpSetRelay {
  enabled: boolean;
  url: string;
  accessSecret?: string;
}

/**
 * 可选的推送提醒（默认关；只发到用户自己的 ntfy 主题，正文只有固定提示，不带会话内容）。没有访问令牌本身。
 */
export interface MobileCpPushState {
  enabled: boolean;
  /** ntfy 主题地址（https://主机/主题；空 = 没设） */
  url: string;
  /** ntfy 访问令牌已存进系统钥匙串 */
  hasToken: boolean;
  /** 最近一次成功推送的毫秒时间戳（0 = 还没有） */
  lastSentAt: number;
  /** 最近一次失败的类别，没有为空 */
  lastError: string;
}

/** setPush 的入参：`token` 不传 = 不改；空字符串 = 删掉 */
export interface MobileCpSetPush {
  enabled: boolean;
  url: string;
  token?: string;
}

export interface MobileCpState {
  /** 「允许手机连接」；关 = 只听 127.0.0.1 */
  enabled: boolean;
  listening: boolean;
  /** 关着时是 127.0.0.1:<端口>；没在监听为空 */
  address: string;
  /** 本机局域网 IPv4（关着时为空） */
  lanAddresses: string[];
  /** 设置里填的「配对链接对外公布的地址」（空 = 自动用本机局域网 IPv4） */
  advertisedHost: string;
  /** 配对链接现在实际会广告的地址（用户填的、或本机第一个局域网 IPv4、或回环） */
  pairingHost: string;
  /** `pairingHost` 对应的可达路径：局域网 / 用户自己搭的通道 / 只在本机 */
  pairingReachability: 'lan' | 'tunnel' | 'loopback';
  pairingOpen: boolean;
  /** 进行中的配对还剩几秒 */
  pairingSecs: number;
  /** 有进行中的短码（状态里没有短码本身；旧内核可能没有这个字段） */
  shortCodeOpen?: boolean;
  /** 进行中的短码还剩几秒 */
  shortCodeSecs?: number;
  /** 正在等电脑确认的手机（只有 id 与显示名） */
  pendingPair?: { id: string; name: string } | null;
  /** 「在局域网里被发现」（mDNS 广告，缺省 = 开）：只给已配对的手机找回电脑的新地址 */
  discoverable: boolean;
  devices: MobileCpDevice[];
  /** 可选的自托管中继（旧内核没有这个字段：按关处理） */
  relay?: MobileCpRelayState;
  /** 可选的推送提醒（旧内核没有这个字段：按关处理） */
  push?: MobileCpPushState;
  /** 文件传输落盘位置与单文件上限（旧内核可能没有） */
  fileTransfer?: { fromPhone: string; toPhone: string; maxBytes: number };
}

/** 配对链接（口令）与它的二维码；`qrDataUrl` 是内核编码好的 data URL，直接当 `<img src>` 用 */
export interface MobileCpPairingLink {
  url: string;
  expiresIn: number;
  qrDataUrl?: string;
}

/** 短码（口令）：只在 `shortCode()` 的这一次结果里出现，已格式化成 XXXX-XXXX */
export interface MobileCpShortCode {
  code: string;
  expiresIn: number;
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
  /** 配对链接对外公布的地址（主机名或 IP，空 = 自动用局域网 IPv4）；之后生成的链接改用它 */
  setAdvertisedHost: (host: string): Promise<MobileCpState> =>
    api.mobileCp.setAdvertisedHost({ host }) as Promise<MobileCpState>,
  /**
   * 「在局域网里被发现」：只决定「允许手机连接」开着时要不要组播 `_nomimobilecp._tcp`。
   * 广告里没有口令 / token / 私钥，新手机仍然要用配对链接；关掉立刻撤回广告。
   */
  setDiscoverable: (on: boolean): Promise<MobileCpState> =>
    api.mobileCp.setDiscoverable({ on }) as Promise<MobileCpState>,
  /** 可选的自托管中继：打开必须是合法的 wss:// 地址（内核再校验一次） */
  setRelay: (input: MobileCpSetRelay): Promise<MobileCpState> =>
    api.mobileCp.setRelay(input) as Promise<MobileCpState>,
  /** 推送提醒：打开必须是 https://主机/主题（内核再校验一次） */
  setPush: (input: MobileCpSetPush): Promise<MobileCpState> =>
    api.mobileCp.setPush(input) as Promise<MobileCpState>,
  /** 发一条固定正文的测试推送 */
  testPush: (): Promise<MobileCpState> => api.mobileCp.testPush() as Promise<MobileCpState>,
  pairingLink: (): Promise<MobileCpPairingLink> =>
    api.mobileCp.pairingLink() as Promise<MobileCpPairingLink>,
  cancelPairing: (): Promise<MobileCpState> =>
    api.mobileCp.cancelPairing() as Promise<MobileCpState>,
  shortCode: (): Promise<MobileCpShortCode> =>
    api.mobileCp.shortCode() as Promise<MobileCpShortCode>,
  cancelShortCode: (): Promise<MobileCpState> =>
    api.mobileCp.cancelShortCode() as Promise<MobileCpState>,
  confirmPair: (id: string): Promise<MobileCpState> =>
    api.mobileCp.confirmPair({ id }) as Promise<MobileCpState>,
  rejectPair: (id: string): Promise<MobileCpState> =>
    api.mobileCp.rejectPair({ id }) as Promise<MobileCpState>,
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
