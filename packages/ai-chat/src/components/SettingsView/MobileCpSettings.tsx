/**
 * 设置 → 隐私与权限 → 手机（docs/design/mobile-control-plane.md）：
 * 「允许手机连接」开关（默认关、打开前确认：会在局域网上监听，每次连接都必须认证）、
 * 配对新手机（内核返回的二维码 + `nomi-phone://pair#…` 链接、本地倒数，过期即收起；
 * 也可显示短码，手机输入后必须在这台电脑上确认才会下发凭据）、
 * 已配对的手机与逐台撤销。
 *
 * - 状态只来自 `mobileCp.state` / `mobileCp.changed`：里面没有口令。开关在读到状态之前显示为关、不可点；
 *   读不到就一直是关 —— 开关永远不会默认成「开」；
 * - 配对链接按口令对待：只在 `pairingLink()` 的一次结果里，留在内存里显示 / 编码进二维码（不请求网络），
 *   不写日志、不进错误消息；过期、取消或关掉开关后整条丢掉；
 * - 二维码是内核返回的 `qrDataUrl`（data URL），直接当 `<img src>` 用；
 * - 对外公布的地址（`mobileCp.setAdvertisedHost`，docs/features/mobile-control-reachability.md）：
 *   只在开着时显示，留空 = 用本机局域网 IP；当前链接实际公布的地址与可达路径来自 `pairingHost` /
 *   `pairingReachability`，失败原因原样显示在输入框下面。
 * - 「让已配对的手机在局域网里找到这台电脑」（`mobileCp.setDiscoverable`，mDNS 广告）：只在开着时显示，
 *   跟着状态里的 `discoverable`（缺省开）走；广告里没有口令，新手机照样要配对链接。
 * - 可选的自托管中继（`mobileCp.setRelay`，默认关）：只在开着时显示；打开前地址必须是合法的 wss://
 *   （`isRelayUrl` 先在这里挡一次，内核再校验）；运营方访问口令只写不读（存系统钥匙串，这里只知道
 *   「有没有」），保存后输入框清空。中继只转发端到端加密的密文、不是真相源，电脑仍然要开着。
 * - 可选的推送提醒（`mobileCp.setPush`，默认关，见 MobileCpPushSection）：只在开着时显示。
 * - 文件传输落盘位置（`fileTransfer`）：只读，显示「From Phone / To Phone」路径与 25 MB 上限；旧内核没有该字段时不显示。
 */
import { isRelayUrl } from '@nomi-ai/contract/app';
import {
  Button,
  Icon,
  Input,
  Notice,
  SettingRow,
  SettingsGroup,
  Switch,
  getLocale,
  t,
} from '@nomi-ai/ui';
import { IconCopy, IconDeviceMobilePlus } from '@tabler/icons-react';
import React, { useCallback, useEffect, useRef, useState } from 'react';

import { hasTransport } from '../../services/api';
import {
  mobileCpClient,
  pairingClock,
  pairingLeft,
  type MobileCpDevice,
  type MobileCpPairingLink,
  type MobileCpRelayState,
  type MobileCpSetRelay,
  type MobileCpState,
  type PairingClock,
} from '../../services/mobileCpClient';
import { confirmDialog } from '../ConfirmDialog';

import { MobileCpPushSection, PUSH_OFF } from './MobileCpPushSection';
import styles from './MobileCpSettings.module.css';

/** 链接的固定前缀；口令在分片里 */
const LINK_PREFIX = 'nomi-phone://pair#';

/** 手头这条配对链接：内存里只放这一次的结果 + 本地到点时刻 */
type Pending = PairingClock &
  Pick<MobileCpPairingLink, 'url' | 'qrDataUrl'> & { initialLeft: number };

const errorText = (e: unknown): string => (e instanceof Error ? e.message : String(e));

/** `pairingReachability` → 一行小字（局域网 / 自建通道 / 只在本机） */
const REACHABILITY_KEY: Record<MobileCpState['pairingReachability'], string> = {
  lan: 'ui.chat-settings.mobile-reachability-lan',
  tunnel: 'ui.chat-settings.mobile-reachability-tunnel',
  loopback: 'ui.chat-settings.mobile-reachability-loopback',
};

/** 旧内核的状态里没有 relay：按关处理 */
const RELAY_OFF: MobileCpRelayState = {
  enabled: false,
  url: '',
  hasAccessSecret: false,
  workers: 0,
  online: 0,
  lastError: '',
};

/** 中继连接状态的一行字（关 / 没有能走中继的手机 / 连接中 / 已连上 n/m / 连不上：类别） */
function relayStatusText(r: MobileCpRelayState): {
  tone: 'info' | 'success' | 'warning';
  text: string;
} {
  if (!r.enabled) return { tone: 'info', text: t('ui.chat-settings.mobile-relay-status-off') };
  if (r.workers === 0)
    return { tone: 'info', text: t('ui.chat-settings.mobile-relay-status-none') };
  if (r.online === r.workers) {
    return {
      tone: 'success',
      text: t('ui.chat-settings.mobile-relay-status-online', r.online, r.workers),
    };
  }
  if (r.lastError) {
    return { tone: 'warning', text: t('ui.chat-settings.mobile-relay-status-error', r.lastError) };
  }
  return {
    tone: 'info',
    text: t('ui.chat-settings.mobile-relay-status-connecting', r.online, r.workers),
  };
}

/**
 * 可选的自托管中继。地址草稿 / 口令草稿只在这里；口令保存后立刻清空，界面上永远不显示已存的口令。
 * 失败原因（本地校验或内核的 BAD_INPUT）显示在输入框下面。
 */
const RelaySection: React.FC<{
  relay: MobileCpRelayState;
  disabled: boolean;
  onSave: (input: MobileCpSetRelay) => Promise<MobileCpState>;
}> = ({ relay, disabled, onSave }) => {
  const [urlDraft, setUrlDraft] = useState<string | null>(null);
  const [secretDraft, setSecretDraft] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const url = (urlDraft ?? relay.url).trim();

  const save = (input: MobileCpSetRelay) => {
    if (input.enabled && !isRelayUrl(input.url)) {
      setError(t('ui.chat-settings.mobile-relay-url-invalid'));
      return;
    }
    setSaving(true);
    setError(null);
    void onSave(input)
      .then(() => {
        setUrlDraft(null);
        if (input.accessSecret !== undefined) {
          setSecretDraft('');
        }
      })
      .catch((e: unknown) => setError(errorText(e)))
      .finally(() => setSaving(false));
  };
  const status = relayStatusText(relay);
  const busy = disabled || saving;

  return (
    <SettingsGroup
      title={t('ui.chat-settings.mobile-relay-title')}
      description={t('ui.chat-settings.mobile-relay-desc')}
    >
      <SettingRow
        title={t('ui.chat-settings.mobile-relay-switch')}
        description={t('ui.chat-settings.mobile-relay-switch-desc')}
      >
        <Switch
          checked={relay.enabled}
          disabled={busy}
          onChange={(on) => save({ enabled: on, url })}
          aria-label={t('ui.chat-settings.mobile-relay-switch')}
          data-testid="mobile-relay-switch"
        />
      </SettingRow>
      <SettingRow title={t('ui.chat-settings.mobile-relay-url-label')}>
        <div className={styles.hostCtl}>
          <Input
            size="sm"
            className={styles.hostField}
            spellCheck={false}
            autoComplete="off"
            maxLength={512}
            placeholder="wss://relay.example.com"
            value={urlDraft ?? relay.url}
            invalid={!!error}
            aria-label={t('ui.chat-settings.mobile-relay-url-label')}
            data-testid="mobile-relay-url"
            onChange={(e) => {
              setUrlDraft(e.target.value);
              setError(null);
            }}
          />
        </div>
      </SettingRow>
      <SettingRow
        title={t('ui.chat-settings.mobile-relay-secret-label')}
        description={t('ui.chat-settings.mobile-relay-secret-desc')}
      >
        <div className={styles.hostCtl}>
          <Input
            size="sm"
            type="password"
            className={styles.hostField}
            spellCheck={false}
            autoComplete="off"
            maxLength={256}
            placeholder={
              relay.hasAccessSecret
                ? t('ui.chat-settings.mobile-relay-secret-saved')
                : t('ui.chat-settings.mobile-relay-secret-placeholder')
            }
            value={secretDraft}
            aria-label={t('ui.chat-settings.mobile-relay-secret-label')}
            data-testid="mobile-relay-secret"
            onChange={(e) => {
              setSecretDraft(e.target.value);
              setError(null);
            }}
          />
          {relay.hasAccessSecret && (
            <Button
              size="sm"
              variant="ghost"
              disabled={busy}
              data-testid="mobile-relay-secret-clear"
              onClick={() => save({ enabled: relay.enabled, url: relay.url, accessSecret: '' })}
            >
              {t('ui.chat-settings.mobile-relay-secret-clear')}
            </Button>
          )}
          <Button
            size="sm"
            variant="secondary"
            disabled={busy}
            data-testid="mobile-relay-save"
            onClick={() =>
              save({
                enabled: relay.enabled,
                url,
                ...(secretDraft ? { accessSecret: secretDraft } : {}),
              })
            }
          >
            {t('ui.foundation.save')}
          </Button>
        </div>
      </SettingRow>
      {error && (
        <Notice tone="danger" data-testid="mobile-relay-error">
          {error}
        </Notice>
      )}
      <Notice tone={status.tone} data-testid="mobile-relay-status">
        {status.text}
      </Notice>
      <p className={styles.hint} data-testid="mobile-relay-hint">
        {t('ui.chat-settings.mobile-relay-hint')}
      </p>
    </SettingsGroup>
  );
};

function formatDate(ms: number): string {
  return ms > 0 ? new Date(ms).toLocaleString(getLocale()) : '';
}

/** 本地倒数：只在定时器回调里更新 state，到 0 触发 onExpire，满足 React Compiler 纯度规则 */
function useCountdown(deadline: number | null, initialLeft: number, onExpire: () => void): number {
  const [tick, setTick] = useState<{ deadline: number; left: number } | null>(null);
  const onExpireRef = useRef(onExpire);
  useEffect(() => {
    onExpireRef.current = onExpire;
  }, [onExpire]);
  useEffect(() => {
    if (deadline == null) return;
    const timer = window.setInterval(() => {
      const rem = pairingLeft({ deadline });
      setTick({ deadline, left: rem });
      if (rem <= 0) {
        window.clearInterval(timer);
        onExpireRef.current();
      }
    }, 1000);
    return () => window.clearInterval(timer);
  }, [deadline]);
  if (deadline == null) return 0;
  return tick?.deadline === deadline ? tick.left : initialLeft;
}

const DeviceList: React.FC<{
  devices: MobileCpDevice[];
  busy: boolean;
  onRevoke: (d: MobileCpDevice) => void;
}> = ({ devices, busy, onRevoke }) => (
  <SettingsGroup
    title={t('ui.chat-settings.mobile-device-list')}
    description={t('ui.chat-settings.mobile-device-list-desc')}
  >
    {devices.length === 0 ? (
      <p className={styles.empty} data-testid="mobile-devices">
        {t('ui.chat-settings.mobile-no-devices')}
      </p>
    ) : (
      <div data-testid="mobile-devices">
        {devices.map((d) => (
          <SettingRow
            key={d.id}
            data-testid="mobile-device"
            title={d.name}
            description={
              <>
                <span>
                  {t('ui.chat-settings.mobile-device-paired-at', formatDate(d.createdAt))}
                </span>
                {' · '}
                <span>
                  {d.lastSeenAt > 0
                    ? t('ui.chat-settings.mobile-device-last-seen', formatDate(d.lastSeenAt))
                    : t('ui.chat-settings.mobile-device-never-seen')}
                </span>
              </>
            }
          >
            <Button
              size="sm"
              variant="danger"
              disabled={busy}
              data-testid={`mobile-revoke`}
              aria-label={t('ui.chat-settings.mobile-revoke-device', d.name)}
              onClick={() => onRevoke(d)}
            >
              {t('ui.chat-settings.mobile-revoke')}
            </Button>
          </SettingRow>
        ))}
      </div>
    )}
  </SettingsGroup>
);

export const MobileCpSettings: React.FC = () => {
  const available = hasTransport();
  /** null = 还没读到状态：开关显示为关且不可点 */
  const [state, setState] = useState<MobileCpState | null>(null);
  const [pairing, setPairing] = useState<Pending | null>(null);
  const [expired, setExpired] = useState(false);
  const [short, setShort] = useState<(PairingClock & { code: string; initialLeft: number }) | null>(
    null,
  );
  const [shortExpired, setShortExpired] = useState(false);
  const [copiedCode, setCopiedCode] = useState(false);
  const [busy, setBusy] = useState(false);
  const [copied, setCopied] = useState(false);
  const [msg, setMsg] = useState<{ tone: 'danger' | 'success'; text: string } | null>(null);
  /** 对外公布地址输入框里还没保存的内容；`null` = 跟着状态走（用户没改过，或保存成功） */
  const [hostDraft, setHostDraft] = useState<string | null>(null);
  /** 保存对外公布地址失败的原因（显示在输入框下面，和上面那条消息分开） */
  const [hostError, setHostError] = useState<string | null>(null);

  const dropLink = useCallback(() => {
    setPairing(null);
    setCopied(false);
  }, []);
  const dropShort = useCallback(() => {
    setShort(null);
    setCopiedCode(false);
  }, []);
  const handleLinkExpire = useCallback(() => {
    dropLink();
    setExpired(true);
  }, [dropLink]);
  const handleShortExpire = useCallback(() => {
    dropShort();
    setShortExpired(true);
  }, [dropShort]);

  const left = useCountdown(pairing?.deadline ?? null, pairing?.initialLeft ?? 0, handleLinkExpire);
  const shortLeft = useCountdown(
    short?.deadline ?? null,
    short?.initialLeft ?? 0,
    handleShortExpire,
  );

  useEffect(() => {
    if (!available) return;
    let alive = true;
    // 事件里的状态没有口令：关掉开关 / 配对不在了，手里这条链接就丢掉
    const adopt = (s: MobileCpState) => {
      if (!alive) return;
      setState(s);
      setPairing((p) => (p && (!s.enabled || !s.pairingOpen) ? null : p));
      setShort((c) => (c && (!s.enabled || !s.shortCodeOpen) ? null : c));
    };
    const off = mobileCpClient.onChanged(adopt);
    void mobileCpClient
      .state()
      .then(adopt)
      .catch(() => {
        /* 读不到就保持「关」：开关不会被默认打开 */
      });
    return () => {
      alive = false;
      off();
    };
  }, [available]);

  const enabled = state?.enabled ?? false;
  const listening = state?.listening ?? false;

  const run = useCallback(async (fn: () => Promise<void>) => {
    setBusy(true);
    setMsg(null);
    try {
      await fn();
    } catch (e) {
      setMsg({ tone: 'danger', text: errorText(e) });
    } finally {
      setBusy(false);
    }
  }, []);

  const toggle = (on: boolean) =>
    void run(async () => {
      if (on) {
        const ok = await confirmDialog({
          message: t('ui.chat-settings.mobile-allow-phone-off-confirm'),
        });
        if (!ok) return;
      }
      const next = await mobileCpClient.setAllowPhone(on);
      if (!on) {
        // 关掉成功后再收起进行中的配对，避免 RPC 失败时丢失界面状态
        dropLink();
        dropShort();
        setExpired(false);
        setShortExpired(false);
      }
      setState(next);
    });

  // 发现开关：失败只显示在底部那条消息里，状态不变（开关仍跟内核回来的值走）
  const toggleDiscoverable = (on: boolean) =>
    run(async () => {
      setState(await mobileCpClient.setDiscoverable(on));
    });

  const pair = () =>
    run(async () => {
      const link = await mobileCpClient.pairingLink();
      const clock = pairingClock(link.expiresIn);
      setExpired(false);
      setCopied(false);
      setPairing({
        ...clock,
        initialLeft: pairingLeft(clock),
        url: link.url,
        qrDataUrl: link.qrDataUrl,
      });
    });

  const cancelPairing = () =>
    run(async () => {
      dropLink();
      setExpired(false);
      setState(await mobileCpClient.cancelPairing());
    });

  const showShort = () =>
    run(async () => {
      const next = await mobileCpClient.shortCode();
      const clock = pairingClock(next.expiresIn);
      setShortExpired(false);
      setCopiedCode(false);
      setShort({ ...clock, initialLeft: pairingLeft(clock), code: next.code });
    });

  const cancelShort = () =>
    run(async () => {
      dropShort();
      setShortExpired(false);
      setState(await mobileCpClient.cancelShortCode());
    });

  const copyCode = () => {
    if (!short) return;
    void navigator.clipboard
      ?.writeText(short.code)
      .then(() => setCopiedCode(true))
      .catch(() => {
        setMsg({ tone: 'danger', text: t('ui.chat-settings.mobile-copy-failed') });
      });
  };

  const confirmPending = (id: string) =>
    run(async () => {
      setState(await mobileCpClient.confirmPair(id));
    });

  const rejectPending = (id: string) =>
    run(async () => {
      setState(await mobileCpClient.rejectPair(id));
    });

  const copy = () => {
    if (!pairing) return;
    void navigator.clipboard
      ?.writeText(pairing.url)
      .then(() => setCopied(true))
      .catch(() => {
        // 只提示「没复制成功」：报错里不带链接
        setMsg({ tone: 'danger', text: t('ui.chat-settings.mobile-copy-failed') });
      });
  };

  // 改了地址 = 之后生成的配对链接换地址：手里那条没用的链接就作废，收起来（口令不留在屏幕上）
  // 失败只显示在输入框下面：不用页面底部那条通用消息，改地址的报错就挨着输入框
  const saveHost = () => {
    const host = (hostDraft ?? '').trim();
    setBusy(true);
    setHostError(null);
    setMsg(null);
    void mobileCpClient
      .setAdvertisedHost(host)
      .then((next) => {
        dropLink();
        setExpired(false);
        setHostDraft(null);
        setState(next);
        setMsg({ tone: 'success', text: t('ui.chat-settings.mobile-advertised-saved') });
      })
      .catch((e: unknown) => setHostError(errorText(e)))
      .finally(() => setBusy(false));
  };

  const revoke = (d: MobileCpDevice) =>
    run(async () => {
      const ok = await confirmDialog({
        message: t('ui.chat-settings.mobile-revoke-confirm', d.name),
        danger: true,
      });
      if (!ok) return;
      setState(await mobileCpClient.revokeDevice(d.id));
    });

  if (!available) return null;

  return (
    <div className={styles.groups}>
      <SettingsGroup title={t('ui.chat-settings.mobile-title')}>
        <SettingRow
          title={t('ui.chat-settings.mobile-allow-phone-title')}
          description={t('ui.chat-settings.mobile-allow-phone-desc')}
        >
          <Switch
            checked={enabled}
            disabled={busy || state === null}
            onChange={toggle}
            aria-label={t('ui.chat-settings.mobile-allow-phone-title')}
            data-testid="mobile-allow-switch"
          />
        </SettingRow>
        {!enabled ? (
          <Notice tone="info" data-testid="mobile-off-hint">
            {t('ui.chat-settings.mobile-off-desc')}
          </Notice>
        ) : (
          listening &&
          state?.address && (
            <Notice tone="info" data-testid="mobile-address">
              {t('ui.chat-settings.mobile-listening-on', state.address)}
            </Notice>
          )
        )}
        {/* 只在允许手机连接时才有意义：关着的时候什么都不广告（见 discovery.go） */}
        {enabled && (
          <SettingRow
            title={t('ui.chat-settings.mobile-discoverable-title')}
            description={t('ui.chat-settings.mobile-discoverable-desc')}
          >
            <Switch
              checked={state?.discoverable ?? true}
              disabled={busy || state === null}
              onChange={(on) => void toggleDiscoverable(on)}
              aria-label={t('ui.chat-settings.mobile-discoverable-title')}
              data-testid="mobile-discoverable-switch"
            />
          </SettingRow>
        )}
        {/* 一直显示：agent 不跑在云端，电脑睡了手机就只能看缓存 */}
        <SettingRow
          title={t('ui.chat-settings.mobile-keep-awake-title')}
          description={t('ui.chat-settings.mobile-keep-awake-desc')}
          data-testid="mobile-keep-awake"
        />
      </SettingsGroup>

      {enabled && (
        <SettingsGroup
          title={t('ui.chat-settings.mobile-advertised-title')}
          description={t('ui.chat-settings.mobile-advertised-desc')}
        >
          <SettingRow title={t('ui.chat-settings.mobile-advertised-label')}>
            <div className={styles.hostCtl}>
              <Input
                size="sm"
                className={styles.hostField}
                spellCheck={false}
                autoComplete="off"
                maxLength={260}
                placeholder={t('ui.chat-settings.mobile-advertised-placeholder')}
                value={hostDraft ?? state?.advertisedHost ?? ''}
                invalid={!!hostError}
                aria-label={t('ui.chat-settings.mobile-advertised-label')}
                aria-describedby="mobile-advertised-hint"
                data-testid="mobile-advertised-input"
                onChange={(e) => {
                  setHostDraft(e.target.value);
                  setHostError(null);
                }}
              />
              <Button
                size="sm"
                variant="secondary"
                disabled={busy || state === null}
                data-testid="mobile-advertised-save"
                onClick={saveHost}
              >
                {t('ui.foundation.save')}
              </Button>
            </div>
          </SettingRow>
          {hostError && (
            <Notice tone="danger" data-testid="mobile-advertised-error">
              {hostError}
            </Notice>
          )}
          {state?.pairingHost && (
            <p className={styles.reach} data-testid="mobile-reachability">
              <span>{t('ui.chat-settings.mobile-advertised-current', state.pairingHost)}</span>
              <span className={styles.reachLabel} data-reachability={state.pairingReachability}>
                {t(REACHABILITY_KEY[state.pairingReachability])}
              </span>
            </p>
          )}
          <p
            id="mobile-advertised-hint"
            className={styles.hint}
            data-testid="mobile-advertised-hint"
          >
            {t('ui.chat-settings.mobile-advertised-hint')}
          </p>
        </SettingsGroup>
      )}

      {enabled && (
        <RelaySection
          relay={state?.relay ?? RELAY_OFF}
          disabled={busy || state === null}
          onSave={async (input) => {
            const next = await mobileCpClient.setRelay(input);
            setState(next);
            return next;
          }}
        />
      )}

      {enabled && (
        <MobileCpPushSection
          push={state?.push ?? PUSH_OFF}
          disabled={busy || state === null}
          onSave={async (input) => {
            const next = await mobileCpClient.setPush(input);
            setState(next);
            return next;
          }}
          onTest={async () => {
            const next = await mobileCpClient.testPush();
            setState(next);
            return next;
          }}
        />
      )}

      {enabled && state?.fileTransfer && (
        <SettingsGroup
          title={t('ui.chat-settings.mobile-files-title')}
          description={t('ui.chat-settings.mobile-files-desc')}
        >
          <SettingRow title={t('ui.chat-settings.mobile-files-from-phone')}>
            <p
              className={`${styles.hint} ${styles.pathValue}`}
              data-testid="mobile-files-from-phone"
            >
              {state.fileTransfer.fromPhone}
            </p>
          </SettingRow>
          <SettingRow title={t('ui.chat-settings.mobile-files-to-phone')}>
            <p className={`${styles.hint} ${styles.pathValue}`} data-testid="mobile-files-to-phone">
              {state.fileTransfer.toPhone}
            </p>
          </SettingRow>
          <p className={styles.hint} data-testid="mobile-files-hint">
            {t('ui.chat-settings.mobile-files-limit')}
          </p>
        </SettingsGroup>
      )}

      <SettingsGroup
        title={t('ui.chat-settings.mobile-pair-title')}
        description={t('ui.chat-settings.mobile-pair-desc')}
      >
        <SettingRow
          title={t('ui.chat-settings.mobile-pair-button')}
          description={
            enabled
              ? t('ui.chat-settings.mobile-pair-desc')
              : t('ui.chat-settings.mobile-pair-hint')
          }
        >
          <Button
            size="sm"
            variant={enabled && !pairing ? 'primary' : 'secondary'}
            disabled={busy || !enabled || !listening || !!pairing}
            data-testid="mobile-pair-button"
            onClick={() => void pair()}
          >
            <Icon icon={IconDeviceMobilePlus} size={14} />
            {t('ui.chat-settings.mobile-pair-button')}
          </Button>
        </SettingRow>
        {pairing && (
          <div className={styles.pair} data-testid="mobile-pairing">
            {pairing.qrDataUrl && (
              <img
                className={styles.qr}
                src={pairing.qrDataUrl}
                alt={t('ui.chat-settings.mobile-qr-alt')}
                data-testid="mobile-pairing-qr"
              />
            )}
            <div className={styles.pairText}>
              <p className={styles.hint}>{t('ui.chat-settings.mobile-link-hint', LINK_PREFIX)}</p>
              <code
                className={styles.link}
                data-testid="mobile-pairing-link"
                aria-label={t('ui.chat-settings.mobile-link')}
              >
                {pairing.url}
              </code>
              <p className={styles.left} data-testid="mobile-pairing-left" aria-live="polite">
                {t('ui.chat-settings.mobile-link-left', left)}
              </p>
              <div className={styles.pairActions}>
                <Button size="sm" data-testid="mobile-copy-link" onClick={copy}>
                  <Icon icon={IconCopy} size={13} />
                  {copied ? t('ui.usage-tools.copied') : t('ui.chat-settings.mobile-copy-link')}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={busy}
                  data-testid="mobile-regen"
                  onClick={() => void pair()}
                >
                  {t('ui.chat-settings.mobile-regen')}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={busy}
                  data-testid="mobile-cancel-pairing"
                  onClick={() => void cancelPairing()}
                >
                  {t('ui.chat-settings.mobile-cancel-pairing')}
                </Button>
              </div>
            </div>
          </div>
        )}
        {expired && !pairing && (
          <Notice tone="warning" data-testid="mobile-pairing-expired">
            <strong>{t('ui.chat-settings.mobile-link-expired')}</strong>{' '}
            {t('ui.chat-settings.mobile-link-expired-desc')}
          </Notice>
        )}
        <SettingRow
          title={t('ui.chat-settings.mobile-short-code-title')}
          description={t('ui.chat-settings.mobile-short-code-desc')}
        >
          <Button
            size="sm"
            variant={enabled && !short ? 'secondary' : 'secondary'}
            disabled={busy || !enabled || !listening || !!short}
            data-testid="mobile-short-code-button"
            onClick={() => void showShort()}
          >
            {t('ui.chat-settings.mobile-short-code-button')}
          </Button>
        </SettingRow>
        {short && (
          <div className={styles.pair} data-testid="mobile-short-code">
            <div className={styles.pairText}>
              <code
                className={styles.code}
                data-testid="mobile-short-code-value"
                aria-label={t('ui.chat-settings.mobile-short-code-alt')}
              >
                {short.code}
              </code>
              <p className={styles.hint}>{t('ui.chat-settings.mobile-short-code-hint')}</p>
              {enabled && state && !state.discoverable && (
                <Notice tone="warning" data-testid="mobile-short-code-discoverable">
                  {t('ui.chat-settings.mobile-short-code-discoverable-hint')}
                </Notice>
              )}
              <p className={styles.left} data-testid="mobile-short-code-left" aria-live="polite">
                {t('ui.chat-settings.mobile-link-left', shortLeft)}
              </p>
              <div className={styles.pairActions}>
                <Button size="sm" data-testid="mobile-copy-short-code" onClick={copyCode}>
                  <Icon icon={IconCopy} size={13} />
                  {copiedCode
                    ? t('ui.usage-tools.copied')
                    : t('ui.chat-settings.mobile-copy-short-code')}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={busy}
                  data-testid="mobile-regen-short-code"
                  onClick={() => void showShort()}
                >
                  {t('ui.chat-settings.mobile-regen-short-code')}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={busy}
                  data-testid="mobile-cancel-short-code"
                  onClick={() => void cancelShort()}
                >
                  {t('ui.chat-settings.mobile-cancel-short-code')}
                </Button>
              </div>
            </div>
          </div>
        )}
        {shortExpired && !short && (
          <Notice tone="warning" data-testid="mobile-short-code-expired">
            <strong>{t('ui.chat-settings.mobile-short-code-expired')}</strong>{' '}
            {t('ui.chat-settings.mobile-short-code-expired-desc')}
          </Notice>
        )}
        {state?.pendingPair && (
          <div className={styles.pending} data-testid="mobile-pending-pair">
            <SettingRow
              title={
                <>
                  <span>{t('ui.chat-settings.mobile-pending-title')}</span>
                  {state.pendingPair.name && (
                    <>
                      {' · '}
                      <span className={styles.pendingName} data-testid="mobile-pending-name">
                        {state.pendingPair.name}
                      </span>
                    </>
                  )}
                </>
              }
              description={t('ui.chat-settings.mobile-pending-desc')}
            >
              <div className={styles.pairActions}>
                <Button
                  size="sm"
                  variant="primary"
                  disabled={busy}
                  data-testid="mobile-pending-confirm"
                  onClick={() => void confirmPending(state.pendingPair!.id)}
                >
                  {t('ui.chat-settings.mobile-pending-confirm')}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={busy}
                  data-testid="mobile-pending-reject"
                  onClick={() => void rejectPending(state.pendingPair!.id)}
                >
                  {t('ui.chat-settings.deny')}
                </Button>
              </div>
            </SettingRow>
          </div>
        )}
      </SettingsGroup>

      <DeviceList devices={state?.devices ?? []} busy={busy} onRevoke={(d) => void revoke(d)} />

      {msg && (
        <Notice tone={msg.tone} role="status" data-testid="mobile-message">
          {msg.text}
        </Notice>
      )}
    </div>
  );
};
