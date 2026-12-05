import { byCli, cliName } from '@nomi-ai/cli-catalog';
/**
 * Agents 的官方账号（docs/development/coding-agents.md）：一个账号 = 一个 CLI 配置目录，
 * 登录由 CLI 自己完成，Nomi 不保存凭据。多个账号可以在不同标签里同时使用；「默认账号」给新标签
 * 与跟随默认的标签用。界面只拿得到身份（邮箱 / 套餐）。
 */
import {
  Badge,
  Button,
  Icon,
  Modal,
  ModalHostContext,
  Notice,
  SettingRow,
  SettingsGroup,
  t,
} from '@nomi-ai/ui';
import {
  IconCopy as Copy,
  IconExternalLink as ExternalLink,
  IconLogin as LogIn,
  IconRotateClockwise as RotateCw,
  IconUserCircle as UserRound,
} from '@tabler/icons-react';
import React, { useCallback, useEffect, useRef, useState } from 'react';

import {
  accountDisplayLabel,
  accountSubtitle,
  cliAccountClient,
  type AccountKind,
  type CliAccount,
  type LoginEvent,
} from '../../services/cliAccountClient';
import {
  busySnapshot,
  confirmedPids,
  stopConfirmedProcesses,
} from '../../services/cliAccountRemoval';
import { confirmDialog, promptDialog } from '../ConfirmDialog';
import { EndpointIcon } from '../EndpointIcon';
import ppStyles from '../ProviderPanel/index.module.css';

import styles from './index.module.css';
import { InlineAccountQuota } from './InlineAccountQuota';

const NAME: Record<AccountKind, string> = byCli(cliName);

const errorText = (e: unknown) => (e instanceof Error ? e.message : String(e));

/**
 * 官方服务以 403 拒绝了登录（地区不受支持 / 代理没生效）：说清原因，按「沿用终端代理」的状态给出下一步。
 * Nomi 从 Finder / Dock 启动时拿不到 ~/.zshrc 里的代理变量，见 apps/desktop-go/internal/core/coding/cli/shellproxy.go。
 */
const BlockedNotice: React.FC<{
  kind: AccountKind;
  event: LoginEvent;
  onRetry: (useShellProxy?: boolean) => void;
}> = ({ kind, event, onRetry }) => {
  const proxy = event.shellProxy;
  let next: string;
  if (proxy && event.useShellProxy) {
    next = t('ui.chat-settings.login-blocked-proxy-used', proxy);
  } else if (proxy) {
    next = t('ui.chat-settings.login-blocked-proxy-off', proxy);
  } else {
    next = t('ui.chat-settings.login-blocked-no-proxy');
  }
  return (
    <Notice tone="danger" data-testid="cli-account-login-error" data-hint="network-blocked">
      <div className={styles.blocked}>
        <strong>{t('ui.chat-settings.login-blocked-title', NAME[kind])}</strong>
        <span>{t('ui.chat-settings.login-blocked-why')}</span>
        <span data-testid="cli-account-login-blocked-next">{next}</span>
        <div className={ppStyles.inline}>
          {proxy && !event.useShellProxy ? (
            <Button
              size="sm"
              variant="primary"
              data-testid="cli-account-login-use-proxy"
              onClick={() => onRetry(true)}
            >
              {t('ui.chat-settings.login-blocked-use-proxy-and-retry')}
            </Button>
          ) : (
            <Button size="sm" data-testid="cli-account-login-retry" onClick={() => onRetry()}>
              <Icon icon={RotateCw} size={13} />
              {t('ui.mascot-theme.retry')}
            </Button>
          )}
        </div>
        {event.message && <code className={styles.blockedRaw}>{event.message}</code>}
      </div>
    </Notice>
  );
};

/** 登录弹窗：显示官方登录页链接、设备码，Claude 还要粘贴授权码 */
const LoginDialog: React.FC<{
  kind: AccountKind;
  event: LoginEvent;
  onClose: () => void;
  onRetry: (useShellProxy?: boolean) => void;
}> = ({ kind, event, onClose, onRetry }) => {
  const [code, setCode] = useState('');
  const [copied, setCopied] = useState(false);
  const openedSession = useRef<string | null>(null);
  // 设备码登录的 CLI 只打印链接；收到完整的链接和设备码后，由桌面应用打开一次。
  useEffect(() => {
    if (
      event.state !== 'waiting' ||
      !event.url ||
      !event.code ||
      openedSession.current === event.id
    )
      return;
    openedSession.current = event.id;
    void cliAccountClient.openUrl(event.url).catch(() => undefined);
  }, [event.id, event.state, event.url, event.code]);
  const busy = event.state === 'starting' || event.state === 'verifying';
  const ended = event.state === 'done' || event.state === 'error' || event.state === 'cancelled';
  const close = () => {
    if (!ended) void cliAccountClient.loginCancel(event.id).catch(() => undefined);
    onClose();
  };
  return (
    <Modal
      open
      onClose={close}
      title={t('ui.chat-settings.sign-in-to-an-official-account', NAME[kind])}
      closeLabel={ended ? t('ui.providers-schedule.close') : t('ui.chat-settings.cancel-sign-in')}
      data-testid="cli-account-login"
    >
      <div className={ppStyles.stack} aria-live="polite">
        {event.state === 'starting' && (
          <p className="cd-muted">{t('ui.chat-settings.starting-sign-in', NAME[kind])}</p>
        )}
        {event.url && !ended && (
          <div className={ppStyles.inline}>
            <span className="cd-muted">
              {event.code
                ? t('ui.chat-settings.open-the-sign-in-page-in-your-browser')
                : t('ui.chat-settings.a-browser-window-should-have-opened-if-not')}
            </span>
            <Button
              size="sm"
              data-testid="cli-account-open-url"
              onClick={() => void cliAccountClient.openUrl(event.url!)}
            >
              <Icon icon={ExternalLink} size={13} />
              {t('ui.chat-settings.open-sign-in-page')}
            </Button>
          </div>
        )}
        {event.code && !ended && (
          <div className={styles.loginCode}>
            <code data-testid="cli-account-code">{event.code}</code>
            <Button
              size="sm"
              variant="ghost"
              aria-label={t('ui.chat-settings.copy-one-time-code')}
              onClick={() => {
                void navigator.clipboard?.writeText(event.code!).then(() => setCopied(true));
              }}
            >
              <Icon icon={Copy} size={13} />
              {copied ? t('ui.usage-tools.copied') : t('ui.knowledge-local.copy')}
            </Button>
          </div>
        )}
        {event.needsCode && !ended && (
          <form
            className={ppStyles.inline}
            onSubmit={(e) => {
              e.preventDefault();
              if (code.trim()) void cliAccountClient.loginInput(event.id, code.trim());
            }}
          >
            <input
              className="cd-input"
              data-testid="cli-account-paste"
              aria-label={t('ui.chat-settings.authorization-code')}
              placeholder={t('ui.chat-settings.after-authorizing-in-the-browser-paste-the-code')}
              value={code}
              autoFocus
              onChange={(e) => setCode(e.target.value)}
            />
            <Button type="submit" variant="primary" disabled={!code.trim()}>
              {t('ui.chat-settings.submit')}
            </Button>
          </form>
        )}
        {event.state === 'waiting' && !event.needsCode && (
          <p className="cd-muted" data-testid="cli-account-waiting">
            {event.message || t('ui.chat-settings.waiting-for-you-to-finish-authorizing-in-the')}
          </p>
        )}
        {busy && event.state === 'verifying' && (
          <p className="cd-muted">{t('ui.chat-settings.verifying')}</p>
        )}
        {event.state === 'done' && (
          <Notice tone="success" data-testid="cli-account-login-done">
            {t(
              'ui.providers-schedule.signed-in-as-you-can-make-it-the',
              (event.account && accountDisplayLabel(event.account)) || '',
            )}
          </Notice>
        )}
        {event.state === 'error' && event.hint === 'network-blocked' && (
          <BlockedNotice kind={kind} event={event} onRetry={onRetry} />
        )}
        {event.state === 'error' && event.hint !== 'network-blocked' && (
          <Notice tone="danger" data-testid="cli-account-login-error">
            {event.message || t('ui.chat-settings.sign-in-failed')}
          </Notice>
        )}
        <p className="cd-muted" style={{ fontSize: 'var(--cd-font-size-xs)' }}>
          {t('ui.providers-schedule.sign-in-happens-in-this-account-s-own', NAME[kind])}
        </p>
      </div>
    </Modal>
  );
};

export const OfficialAccounts: React.FC<{ kind: AccountKind }> = ({ kind }) => {
  const [accounts, setAccounts] = useState<CliAccount[]>([]);
  const [login, setLogin] = useState<LoginEvent | null>(null);
  const [loginGeneration, setLoginGeneration] = useState(0);
  // 只接收本页主动发起且尚未关闭的登录；保留先于启动响应到达的进度。
  const loginAttempt = useRef<{ id?: string; events: Map<string, LoginEvent> } | null>(null);
  const [msg, setMsg] = useState<{ tone: 'success' | 'danger'; text: string } | null>(null);
  const [busy, setBusy] = useState<string | null>(null);
  /** 上次登录用的账号（undefined = 新建账号），给「重试」用 */
  const [loginAccount, setLoginAccount] = useState<string | undefined>(undefined);

  const reload = useCallback(
    () =>
      cliAccountClient
        .list(kind)
        .then(setAccounts)
        .catch(() => undefined),
    [kind],
  );

  useEffect(() => {
    let alive = true;
    void cliAccountClient
      .list(kind)
      .then((l) => alive && setAccounts(l))
      .catch(() => undefined);
    // 打开时用 CLI 自己的状态命令读一次身份（不读凭据）
    void cliAccountClient
      .refresh(kind)
      .then((l) => alive && setAccounts(l))
      .catch(() => undefined);
    const off1 = cliAccountClient.onChanged(() => void reload());
    const off2 = cliAccountClient.onLogin((e) => {
      const attempt = loginAttempt.current;
      if (e.kind !== kind || !attempt) return;
      if (!attempt.id) {
        attempt.events.set(e.id, e);
        return;
      }
      if (attempt.id !== e.id) return;
      if (e.state === 'cancelled') {
        loginAttempt.current = null;
        setLogin(null);
      } else {
        setLogin(e);
      }
      if (e.state === 'done' || e.state === 'error' || e.state === 'cancelled') void reload();
    });
    return () => {
      alive = false;
      off1();
      off2();
      const attempt = loginAttempt.current;
      loginAttempt.current = null;
      if (attempt?.id) void cliAccountClient.loginCancel(attempt.id).catch(() => undefined);
    };
  }, [kind, reload]);

  const run = async (key: string, fn: () => Promise<unknown>, ok?: string) => {
    setBusy(key);
    setMsg(null);
    try {
      await fn();
      if (ok) setMsg({ tone: 'success', text: ok });
      await reload();
    } catch (e) {
      setMsg({ tone: 'danger', text: errorText(e) });
    } finally {
      setBusy(null);
    }
  };

  const loginBusy =
    !!login && login.state !== 'done' && login.state !== 'error' && login.state !== 'cancelled';
  const startLogin = (accountId?: string) => {
    setLoginAccount(accountId);
    setLoginGeneration((n) => n + 1);
    setMsg(null);
    const attempt: { id?: string; events: Map<string, LoginEvent> } = { events: new Map() };
    loginAttempt.current = attempt;
    void cliAccountClient
      .loginStart(kind, accountId)
      .then((e) => {
        if (loginAttempt.current !== attempt) {
          void cliAccountClient.loginCancel(e.id).catch(() => undefined);
          return;
        }
        attempt.id = e.id;
        const latest = attempt.events.get(e.id) ?? e;
        attempt.events.clear();
        if (latest.state === 'cancelled') {
          loginAttempt.current = null;
          setLogin(null);
        } else {
          setLogin(latest);
        }
      })
      .catch((e) => {
        if (loginAttempt.current !== attempt) return;
        loginAttempt.current = null;
        setLogin(null);
        setMsg({ tone: 'danger', text: errorText(e) });
      });
  };
  // 登录被拒时「沿用终端代理并重试」：开关本身在「通用」里（对所有 agent 生效）
  const setUseShellProxy = (on: boolean) =>
    cliAccountClient
      .setNetwork(on)
      .then(() => undefined)
      .catch((e) => setMsg({ tone: 'danger', text: errorText(e) }));
  const retryLogin = async (useShellProxy?: boolean) => {
    if (useShellProxy) await setUseShellProxy(true);
    startLogin(loginAccount);
  };

  return (
    <SettingsGroup
      title={t('ui.chat-settings.official-accounts')}
      data-testid={`cli-accounts-${kind}`}
      description={t(
        'ui.providers-schedule.each-account-has-its-own-configuration-folder-and',
        NAME[kind],
      )}
      actions={
        <>
          <Button
            size="sm"
            variant="ghost"
            disabled={!!busy}
            data-testid="cli-accounts-refresh"
            onClick={() => void run('refresh', () => cliAccountClient.refresh(kind))}
          >
            {busy === 'refresh' ? t('ui.usage-tools.refreshing') : t('ui.knowledge-local.refresh')}
          </Button>
          <Button
            size="sm"
            variant="primary"
            disabled={!!busy || loginBusy}
            data-testid="cli-accounts-add"
            onClick={() => startLogin()}
          >
            <Icon icon={LogIn} size={14} />
            {t('ui.chat-settings.add-official-account')}
          </Button>
        </>
      }
    >
      {msg && (
        <Notice tone={msg.tone} data-testid="cli-accounts-msg">
          {msg.text}
        </Notice>
      )}
      {accounts.some((a) => (a.problems?.length ?? 0) > 0) && (
        <Notice tone="warning" data-testid="cli-accounts-home-problems">
          {t('ui.chat-settings.some-account-shared-directory-links-failed-common-on')}
        </Notice>
      )}
      {accounts.map((a) => {
        const display = accountDisplayLabel(a);
        const desc = accountSubtitle(a, { includePlan: false });
        const showInlineQuota = a.active && a.loggedIn && !a.needsLogin;
        return (
          <React.Fragment key={a.id}>
            <SettingRow
              data-testid="cli-account-card"
              data-active={a.active ? '1' : undefined}
              title={
                <span className={styles.accountTitle}>
                  <EndpointIcon backend={kind} size={18} decorative />
                  <span>{display}</span>
                  {a.identity?.plan && <Badge tone="neutral">{a.identity.plan}</Badge>}
                  {a.active && (
                    <Badge tone="success" data-testid="cli-account-current">
                      {t('ui.providers-schedule.default')}
                    </Badge>
                  )}
                  {a.needsLogin ? (
                    <Badge tone="warning" data-testid="cli-account-needs-login">
                      {t('ui.providers-schedule.sign-in-again')}
                    </Badge>
                  ) : (
                    !a.loggedIn && <Badge tone="warning">{t('ui.models.not-signed-in')}</Badge>
                  )}
                  {a.inUse > 0 && (
                    <Badge tone="neutral">
                      {t('ui.providers-schedule.used-by-tab-s', String(a.inUse))}
                    </Badge>
                  )}
                </span>
              }
              description={
                <>
                  {desc || undefined}
                  {a.duplicateOf && (
                    <Notice tone="warning" data-testid="cli-account-duplicate">
                      {t(
                        'ui.providers-schedule.this-identity-is-also-signed-in-under-when',
                        a.duplicateOf,
                      )}
                    </Notice>
                  )}
                </>
              }
            >
              {!a.active && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={!!busy}
                  data-testid="cli-account-activate"
                  onClick={() =>
                    void run(
                      `a:${a.id}`,
                      () => cliAccountClient.setDefault(kind, a.id),
                      t(
                        'ui.providers-schedule.default-account-changed-to-tabs-that-follow-the',
                        display,
                      ),
                    )
                  }
                >
                  {busy === `a:${a.id}`
                    ? t('ui.providers-schedule.setting')
                    : t('ui.providers-schedule.make-default')}
                </Button>
              )}
              {(!a.loggedIn || a.needsLogin) && (
                <Button
                  size="sm"
                  variant="secondary"
                  disabled={!!busy || loginBusy}
                  data-testid="cli-account-login"
                  onClick={() => startLogin(a.id)}
                >
                  {a.needsLogin
                    ? t('ui.providers-schedule.sign-in-again-action')
                    : t('ui.providers-schedule.sign-in')}
                </Button>
              )}
              {a.terminalCommand && (
                <Button
                  size="sm"
                  variant="ghost"
                  data-testid="cli-account-terminal"
                  title={a.terminalCommand}
                  onClick={() =>
                    void navigator.clipboard?.writeText(a.terminalCommand!).then(() =>
                      setMsg({
                        tone: 'success',
                        text: t(
                          'ui.providers-schedule.copied-the-terminal-command',
                          a.terminalCommand!,
                        ),
                      }),
                    )
                  }
                >
                  <Icon icon={Copy} size={13} />
                  {t('ui.providers-schedule.terminal-command')}
                </Button>
              )}
              <Button
                size="sm"
                variant="ghost"
                disabled={!!busy}
                onClick={async () => {
                  const next = await promptDialog({
                    title: t('ui.chat-settings.account-name'),
                    defaultValue: a.label,
                  });
                  if (next && next.trim() && next.trim() !== a.label)
                    void run(`r:${a.id}`, () => cliAccountClient.rename(a.id, next.trim()));
                }}
              >
                {t('ui.cli-monitor.rename')}
              </Button>
              <Button
                size="sm"
                variant="ghost"
                disabled={!!busy}
                data-testid="cli-account-remove"
                onClick={async () => {
                  if (
                    !(await confirmDialog({
                      message: t(
                        'ui.providers-schedule.remove-the-account-will-be-signed-out-in',
                        display,
                        NAME[kind],
                      ),
                      danger: true,
                    }))
                  )
                    return;
                  void run(`d:${a.id}`, async () => {
                    try {
                      await cliAccountClient.remove(a.id);
                    } catch (e) {
                      // Nomi 之外还有 CLI 进程在用这个账号：说明是哪些进程，用户确认后由 Nomi 结束它们再删除。
                      // 确认的是弹窗列出的这批进程（#426）：内核只结束它们，范围变了会再报 external-busy，再确认一次；
                      // 取消就什么都不结束，也不报成功
                      if ((e as { code?: unknown }).code === 'external-busy') {
                        const failed = await stopConfirmedProcesses(
                          a.id,
                          confirmedPids(e, busySnapshot(e) ?? []),
                          e,
                          (list, retry) =>
                            confirmDialog({
                              // 第一次用内核给的文案（和弹窗里列出的进程一致）；范围变了就明说没结束任何进程、重新确认
                              message: retry
                                ? t(
                                    'ui.chat-settings.stop-processes-range-changed',
                                    display,
                                    list.join(', '),
                                  )
                                : t(
                                    'ui.chat-settings.stop-these-cli-processes-and-remove-the-account',
                                    (e as Error).message,
                                    display,
                                  ),
                              confirmLabel: t('ui.chat-settings.stop-processes-and-remove'),
                              danger: true,
                            }),
                          (rid, opts) => cliAccountClient.remove(rid, opts),
                        );
                        if (failed) throw failed;
                        return;
                      }
                      // 按错误码判断（文案随语言变）：无法确认 Nomi 之外的 CLI 进程是否在用 → 让用户再确认一次后强制删除
                      if (
                        (e as { code?: unknown }).code === 'unknown-live' &&
                        (await confirmDialog({
                          message: t(
                            'ui.chat-settings.nomi-could-not-confirm-whether-a-cli-is',
                            display,
                          ),
                          danger: true,
                        }))
                      ) {
                        await cliAccountClient.remove(a.id, { force: true });
                        return;
                      }
                      throw e;
                    }
                  });
                }}
              >
                {t('ui.foundation.delete')}
              </Button>
            </SettingRow>
            {showInlineQuota && <InlineAccountQuota kind={kind} />}
          </React.Fragment>
        );
      })}
      {accounts.length === 0 && (
        <p className={styles.empty} data-testid="cli-accounts-empty">
          <Icon icon={UserRound} size={14} />
          {t('ui.providers-schedule.no-official-accounts-yet')}
        </p>
      )}
      {login && (
        // 设置页本身是内嵌面板；登录始终使用独立弹窗，不继承外层的宿主模式。
        <ModalHostContext.Provider value={null}>
          <LoginDialog
            key={loginGeneration}
            kind={kind}
            event={login}
            onClose={() => {
              loginAttempt.current = null;
              setLogin(null);
            }}
            onRetry={(p) => void retryLogin(p)}
          />
        </ModalHostContext.Provider>
      )}
    </SettingsGroup>
  );
};
