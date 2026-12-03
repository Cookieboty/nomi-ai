/**
 * 设置 → 实验性功能 → 手机连接（docs/design/mobile-control-plane.md）：
 * 1. 手机连接：总开关（默认关、打开前确认）、监听状态与电脑休眠提示；
 * 2. 扫码绑定手机：首次开启无已绑定设备时自动生成绑定二维码；提供扫码引导、刷新/复制/收起、
 *    隐藏原始链接折叠区、配对码备用绑定、短码待确认卡片以及扫码成功即时提示；
 * 3. 已配对的手机：查看并撤销已授权设备；
 * 4. 手机连接方式：通过 Tabs 切换「局域网（mDNS）」「自建通道」「自托管中继」三种连接方式
 *   （推送提醒已统一放到手机端配置，电脑端默认实时下发事件）。
 *
 * - 状态只来自 `mobileCp.state` / `mobileCp.changed`：里面没有口令。开关在读到状态之前显示为关、不可点；
 * - 配对链接按口令对待：只在 `pairingLink()` 的一次结果里，留在内存里显示 / 编码进二维码（不请求网络），
 *   不写日志、不进错误消息；过期、取消、绑新设备成功或关掉开关后整条丢掉；
 * - 二维码是内核返回的 `qrDataUrl`（data URL），直接当 `<img src>` 用。
 */
import { isRelayUrl } from '@nomi-ai/contract/app';
import {
  Button,
  Disclosure,
  Icon,
  Input,
  Notice,
  SettingRow,
  SettingsGroup,
  Switch,
  Tabs,
  getLocale,
  t,
} from '@nomi-ai/ui';
import { IconCopy, IconQrcode } from '@tabler/icons-react';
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

import styles from './MobileCpSettings.module.css';

/** 连接方式标签页：局域网直连（mDNS） / 自建通道 / 自托管中继 */
type ConnTab = 'lan' | 'tunnel' | 'relay';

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
 * 可选的自托管中继面板。地址草稿 / 口令草稿只在这里；口令保存后立刻清空，界面上永远不显示已存的口令。
 */
const RelayPanel: React.FC<{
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
    <>
      <p className={styles.panelDesc}>{t('ui.chat-settings.mobile-relay-desc')}</p>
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
    </>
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
              data-testid="mobile-revoke"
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
  const [hostDraft, setHostDraft] = useState<string | null>(null);
  const [hostError, setHostError] = useState<string | null>(null);
  const [connTab, setConnTab] = useState<ConnTab>('lan');
  const knownDeviceIdsRef = useRef<Set<string> | null>(null);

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

  const applyPairingLink = useCallback((link: MobileCpPairingLink) => {
    const clock = pairingClock(link.expiresIn);
    setExpired(false);
    setCopied(false);
    setPairing({
      ...clock,
      initialLeft: pairingLeft(clock),
      url: link.url,
      qrDataUrl: link.qrDataUrl,
    });
  }, []);

  /**
   * 同步来自内核的最新状态：
   * 若检测到新设备加入（扫码或短码确认成功），立即收起配对口令并给出成功提示。
   */
  const syncState = useCallback(
    (s: MobileCpState) => {
      const nextIds = new Set(s.devices.map((d) => d.id));
      const prevIds = knownDeviceIdsRef.current;
      if (prevIds === null) {
        knownDeviceIdsRef.current = nextIds;
      } else {
        const added = s.devices.find((d) => !prevIds.has(d.id));
        knownDeviceIdsRef.current = nextIds;
        if (added) {
          dropLink();
          dropShort();
          setExpired(false);
          setShortExpired(false);
          setMsg({
            tone: 'success',
            text: t('ui.chat-settings.mobile-pair-success', added.name),
          });
        }
      }
      setState(s);
      setPairing((p) => (p && (!s.enabled || !s.pairingOpen) ? null : p));
      setShort((c) => (c && (!s.enabled || !s.shortCodeOpen) ? null : c));
    },
    [dropLink, dropShort],
  );

  useEffect(() => {
    if (!available) return;
    let alive = true;
    const adopt = (s: MobileCpState) => {
      if (!alive) return;
      syncState(s);
    };
    const off = mobileCpClient.onChanged(adopt);
    void mobileCpClient
      .state()
      .then((s) => {
        if (!alive) return;
        setMsg(null);
        syncState(s);
      })
      .catch((e: unknown) => {
        /* 读不到就保持「关」：开关不会被默认打开，同时展示失败原因便于排查 */
        if (!alive) return;
        setMsg({ tone: 'danger', text: errorText(e) });
      });
    return () => {
      alive = false;
      off();
    };
  }, [available, syncState]);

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
          title: t('ui.chat-settings.mobile-allow-phone-confirm-title'),
          message: t('ui.chat-settings.mobile-allow-phone-off-confirm'),
        });
        if (!ok) return;
      }
      const next = await mobileCpClient.setAllowPhone(on);
      if (!on) {
        dropLink();
        dropShort();
        setExpired(false);
        setShortExpired(false);
      }
      syncState(next);
      // 首次打开且尚未绑定任何设备时自动弹出绑定二维码，减少一次手动点击
      if (on && next.enabled && next.listening && next.devices.length === 0) {
        try {
          applyPairingLink(await mobileCpClient.pairingLink());
        } catch {
          // 开关已打开；即使自动取码失败，用户仍可手动点「扫码绑定手机」
        }
      }
    });

  const toggleDiscoverable = (on: boolean) =>
    run(async () => {
      syncState(await mobileCpClient.setDiscoverable(on));
    });

  const pair = () =>
    run(async () => {
      applyPairingLink(await mobileCpClient.pairingLink());
    });

  const cancelPairing = () =>
    run(async () => {
      dropLink();
      setExpired(false);
      syncState(await mobileCpClient.cancelPairing());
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
      syncState(await mobileCpClient.cancelShortCode());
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
      syncState(await mobileCpClient.confirmPair(id));
    });

  const rejectPending = (id: string) =>
    run(async () => {
      syncState(await mobileCpClient.rejectPair(id));
    });

  const copy = () => {
    if (!pairing) return;
    void navigator.clipboard
      ?.writeText(pairing.url)
      .then(() => setCopied(true))
      .catch(() => {
        setMsg({ tone: 'danger', text: t('ui.chat-settings.mobile-copy-failed') });
      });
  };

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
        syncState(next);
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
      syncState(await mobileCpClient.revokeDevice(d.id));
    });

  if (!available) return null;

  const canPair = !busy && enabled && listening;

  return (
    <div className={styles.groups}>
      {/* 卡片 1：手机连接总开关 + 运行状态 */}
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
        <p className={styles.keepAwakeHint} data-testid="mobile-keep-awake">
          {t('ui.chat-settings.mobile-keep-awake-desc')}
        </p>
      </SettingsGroup>

      {/* 卡片 2：首屏核心——扫码绑定手机 */}
      <SettingsGroup
        title={t('ui.chat-settings.mobile-pair-title')}
        description={t('ui.chat-settings.mobile-pair-desc')}
      >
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

        {!pairing ? (
          <div className={styles.scanPrompt}>
            <button
              type="button"
              className={styles.scanPreviewBox}
              disabled={!canPair}
              aria-label={t('ui.chat-settings.mobile-pair-button')}
              onClick={() => void pair()}
            >
              <Icon icon={IconQrcode} size={36} />
            </button>
            <div className={styles.scanPromptText}>
              <p className={styles.hint}>
                {enabled
                  ? t('ui.chat-settings.mobile-scan-ready-desc')
                  : t('ui.chat-settings.mobile-pair-hint')}
              </p>
              <div className={styles.pairActions}>
                <Button
                  size="sm"
                  variant={enabled ? 'primary' : 'secondary'}
                  disabled={!canPair}
                  data-testid="mobile-pair-button"
                  onClick={() => void pair()}
                >
                  <Icon icon={IconQrcode} size={14} />
                  {t('ui.chat-settings.mobile-pair-button')}
                </Button>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={!canPair || !!short}
                  data-testid="mobile-short-code-button"
                  onClick={() => void showShort()}
                >
                  {t('ui.chat-settings.mobile-short-code-button')}
                </Button>
              </div>
            </div>
          </div>
        ) : (
          <>
            <div className={styles.pairToolbar}>
              <div className={styles.pairActions}>
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={!canPair}
                  data-testid="mobile-pair-button"
                  onClick={() => void pair()}
                >
                  <Icon icon={IconQrcode} size={14} />
                  {t('ui.chat-settings.mobile-pair-button')}
                </Button>
                <Button
                  size="sm"
                  variant="ghost"
                  disabled={!canPair || !!short}
                  data-testid="mobile-short-code-button"
                  onClick={() => void showShort()}
                >
                  {t('ui.chat-settings.mobile-short-code-button')}
                </Button>
              </div>
            </div>
            <div className={styles.pair} data-testid="mobile-pairing">
              {pairing.qrDataUrl && (
                <div className={styles.qrWrap}>
                  <img
                    className={styles.qr}
                    src={pairing.qrDataUrl}
                    alt={t('ui.chat-settings.mobile-qr-alt')}
                    data-testid="mobile-pairing-qr"
                  />
                </div>
              )}
              <div className={styles.pairText}>
                <p className={styles.scanSteps}>{t('ui.chat-settings.mobile-scan-steps')}</p>
                <p className={styles.hint}>{t('ui.chat-settings.mobile-link-hint', LINK_PREFIX)}</p>
                <p className={styles.left} data-testid="mobile-pairing-left" aria-live="polite">
                  {t('ui.chat-settings.mobile-link-left', left)}
                </p>
                <div className={styles.pairActions}>
                  <Button
                    size="sm"
                    variant="secondary"
                    disabled={busy}
                    data-testid="mobile-regen"
                    onClick={() => void pair()}
                  >
                    {t('ui.chat-settings.mobile-regen')}
                  </Button>
                  <Button size="sm" variant="ghost" data-testid="mobile-copy-link" onClick={copy}>
                    <Icon icon={IconCopy} size={13} />
                    {copied ? t('ui.usage-tools.copied') : t('ui.chat-settings.mobile-copy-link')}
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
                <Disclosure
                  summary={t('ui.chat-settings.mobile-link-raw-toggle')}
                  className={styles.rawLinkDisclosure}
                >
                  <code
                    className={styles.link}
                    data-testid="mobile-pairing-link"
                    aria-label={t('ui.chat-settings.mobile-link')}
                  >
                    {pairing.url}
                  </code>
                </Disclosure>
              </div>
            </div>
          </>
        )}

        {expired && !pairing && (
          <Notice tone="warning" data-testid="mobile-pairing-expired">
            <strong>{t('ui.chat-settings.mobile-link-expired')}</strong>{' '}
            {t('ui.chat-settings.mobile-link-expired-desc')}
          </Notice>
        )}

        {short && (
          <div className={styles.pair} data-testid="mobile-short-code">
            <div className={styles.pairText}>
              <p className={styles.hint}>{t('ui.chat-settings.mobile-short-code-desc')}</p>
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
      </SettingsGroup>

      {/* 卡片 3：已配对设备 */}
      <DeviceList devices={state?.devices ?? []} busy={busy} onRevoke={(d) => void revoke(d)} />

      {/* 卡片 4：手机连接方式（局域网 / 自建通道 / 自托管中继） */}
      {enabled && (
        <SettingsGroup
          title={t('ui.chat-settings.mobile-conn-methods-title')}
          description={t('ui.chat-settings.mobile-conn-methods-desc')}
          data-testid="mobile-conn-methods"
        >
          <Tabs<ConnTab>
            className={styles.connTabs}
            aria-label={t('ui.chat-settings.mobile-conn-methods-title')}
            value={connTab}
            onChange={setConnTab}
            items={[
              {
                value: 'lan',
                label: t('ui.chat-settings.mobile-reachability-lan'),
                testId: 'mobile-conn-tab-lan',
              },
              {
                value: 'tunnel',
                label: t('ui.chat-settings.mobile-reachability-tunnel'),
                testId: 'mobile-conn-tab-tunnel',
              },
              {
                value: 'relay',
                label: t('ui.chat-settings.mobile-conn-tab-relay'),
                testId: 'mobile-conn-tab-relay',
              },
            ]}
          />

          <div
            role="tabpanel"
            className={styles.connPanel}
            hidden={connTab !== 'lan'}
            data-testid="mobile-conn-panel-lan"
          >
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
          </div>

          <div
            role="tabpanel"
            className={styles.connPanel}
            hidden={connTab !== 'tunnel'}
            data-testid="mobile-conn-panel-tunnel"
          >
            <p className={styles.panelDesc}>{t('ui.chat-settings.mobile-advertised-desc')}</p>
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
          </div>

          <div
            role="tabpanel"
            className={styles.connPanel}
            hidden={connTab !== 'relay'}
            data-testid="mobile-conn-panel-relay"
          >
            <RelayPanel
              relay={state?.relay ?? RELAY_OFF}
              disabled={busy || state === null}
              onSave={async (input) => {
                const next = await mobileCpClient.setRelay(input);
                syncState(next);
                return next;
              }}
            />
          </div>
        </SettingsGroup>
      )}

      {msg && (
        <Notice tone={msg.tone} role="status" data-testid="mobile-message">
          {msg.text}
        </Notice>
      )}
    </div>
  );
};
