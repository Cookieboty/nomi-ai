/**
 * 设置 → 隐私与权限 → 手机 → 推送提醒（可选，`mobileCp.setPush` / `mobileCp.testPush`）。
 *
 * - 默认关；只发到用户自己的 ntfy 主题（https://主机/主题，`isPushUrl` 先在这里挡一次，内核再校验）；
 * - 推送正文是固定提示（有操作在等你批准 / 一个会话这一轮完成了），没有会话标题、消息、工具参数或会话 id；
 * - 访问令牌只写不读：存进系统钥匙串，这里只知道「有没有」，保存后输入框清空；
 * - APNs / FCM 只能经用户自己的中继（这一版没有），这里不提供任何 Nomi 托管的推送。
 */
import { isPushUrl } from '@nomi-ai/contract/app';
import {
  Button,
  Input,
  Notice,
  SettingRow,
  SettingsGroup,
  Switch,
  getLocale,
  t,
} from '@nomi-ai/ui';
import React, { useState } from 'react';

import type {
  MobileCpPushState,
  MobileCpSetPush,
  MobileCpState,
} from '../../services/mobileCpClient';

import styles from './MobileCpSettings.module.css';

/** 旧内核的状态里没有 push：按关处理 */
export const PUSH_OFF: MobileCpPushState = {
  enabled: false,
  url: '',
  hasToken: false,
  lastSentAt: 0,
  lastError: '',
};

const errorText = (e: unknown): string => (e instanceof Error ? e.message : String(e));

function pushStatus(p: MobileCpPushState): { tone: 'info' | 'success' | 'warning'; text: string } {
  if (!p.enabled) return { tone: 'info', text: t('ui.chat-settings.mobile-push-status-off') };
  if (p.lastError) {
    return { tone: 'warning', text: t('ui.chat-settings.mobile-push-status-error', p.lastError) };
  }
  if (p.lastSentAt > 0) {
    return {
      tone: 'success',
      text: t(
        'ui.chat-settings.mobile-push-status-sent',
        new Date(p.lastSentAt).toLocaleString(getLocale()),
      ),
    };
  }
  return { tone: 'info', text: t('ui.chat-settings.mobile-push-status-on') };
}

export const MobileCpPushSection: React.FC<{
  push: MobileCpPushState;
  disabled: boolean;
  onSave: (input: MobileCpSetPush) => Promise<MobileCpState>;
  onTest: () => Promise<MobileCpState>;
}> = ({ push, disabled, onSave, onTest }) => {
  const [urlDraft, setUrlDraft] = useState<string | null>(null);
  const [tokenDraft, setTokenDraft] = useState('');
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  const url = (urlDraft ?? push.url).trim();
  const busy = disabled || saving;

  const run = (fn: () => Promise<unknown>, after?: () => void) => {
    setSaving(true);
    setError(null);
    void fn()
      .then(() => after?.())
      .catch((e: unknown) => setError(errorText(e)))
      .finally(() => setSaving(false));
  };
  const save = (input: MobileCpSetPush) => {
    if (input.enabled && !isPushUrl(input.url)) {
      setError(t('ui.chat-settings.mobile-push-url-invalid'));
      return;
    }
    run(
      () => onSave(input),
      () => {
        setUrlDraft(null);
        if (input.token !== undefined) {
          setTokenDraft('');
        }
      },
    );
  };
  const status = pushStatus(push);

  return (
    <SettingsGroup
      title={t('ui.chat-settings.mobile-push-title')}
      description={t('ui.chat-settings.mobile-push-desc')}
    >
      <SettingRow
        title={t('ui.chat-settings.mobile-push-switch')}
        description={t('ui.chat-settings.mobile-push-switch-desc')}
      >
        <Switch
          checked={push.enabled}
          disabled={busy}
          onChange={(on) => save({ enabled: on, url })}
          aria-label={t('ui.chat-settings.mobile-push-switch')}
          data-testid="mobile-push-switch"
        />
      </SettingRow>
      <SettingRow title={t('ui.chat-settings.mobile-push-url-label')}>
        <div className={styles.hostCtl}>
          <Input
            size="sm"
            className={styles.hostField}
            spellCheck={false}
            autoComplete="off"
            maxLength={512}
            placeholder="https://ntfy.example.com/your-topic"
            value={urlDraft ?? push.url}
            invalid={!!error}
            aria-label={t('ui.chat-settings.mobile-push-url-label')}
            data-testid="mobile-push-url"
            onChange={(e) => {
              setUrlDraft(e.target.value);
              setError(null);
            }}
          />
        </div>
      </SettingRow>
      <SettingRow
        title={t('ui.chat-settings.mobile-push-token-label')}
        description={t('ui.chat-settings.mobile-push-token-desc')}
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
              push.hasToken
                ? t('ui.chat-settings.mobile-relay-secret-saved')
                : t('ui.chat-settings.mobile-relay-secret-placeholder')
            }
            value={tokenDraft}
            aria-label={t('ui.chat-settings.mobile-push-token-label')}
            data-testid="mobile-push-token"
            onChange={(e) => {
              setTokenDraft(e.target.value);
              setError(null);
            }}
          />
          {push.hasToken && (
            <Button
              size="sm"
              variant="ghost"
              disabled={busy}
              data-testid="mobile-push-token-clear"
              onClick={() => save({ enabled: push.enabled, url: push.url, token: '' })}
            >
              {t('ui.chat-settings.mobile-push-token-clear')}
            </Button>
          )}
          <Button
            size="sm"
            variant="secondary"
            disabled={busy}
            data-testid="mobile-push-save"
            onClick={() =>
              save({ enabled: push.enabled, url, ...(tokenDraft ? { token: tokenDraft } : {}) })
            }
          >
            {t('ui.foundation.save')}
          </Button>
          <Button
            size="sm"
            variant="ghost"
            disabled={busy || !push.enabled}
            data-testid="mobile-push-test"
            onClick={() => run(onTest)}
          >
            {t('ui.chat-settings.mobile-push-test')}
          </Button>
        </div>
      </SettingRow>
      {error && (
        <Notice tone="danger" data-testid="mobile-push-error">
          {error}
        </Notice>
      )}
      <Notice tone={status.tone} data-testid="mobile-push-status">
        {status.text}
      </Notice>
      <p className={styles.hint} data-testid="mobile-push-hint">
        {t('ui.chat-settings.mobile-push-hint')}
      </p>
    </SettingsGroup>
  );
};
