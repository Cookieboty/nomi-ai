/**
 * 设置 → 关于：本仓库贡献者纪念卡。版式来自 @nomi-ai/contributor-cards，和官网同一套。
 */
import {
  bundledEdition,
  rasterizeSvgToPng,
  renderCardSvg,
  type CardEdition,
  type PublishedCard,
} from '@nomi-ai/contributor-cards';
import { Button, FormField, Input, t } from '@nomi-ai/ui';
import React, { useEffect, useState } from 'react';

import styles from './ContributorCards.module.css';

const LOGIN_KEY = 'ai-chat:about:contributorLogin';

function readLogin(): string {
  try {
    return window.localStorage.getItem(LOGIN_KEY) ?? '';
  } catch {
    return '';
  }
}

function writeLogin(login: string): void {
  try {
    if (login) window.localStorage.setItem(LOGIN_KEY, login);
    else window.localStorage.removeItem(LOGIN_KEY);
  } catch {
    /* ignore */
  }
}

function fileName(card: PublishedCard, ext: 'svg' | 'png'): string {
  return `${card.serial.replace('#', '')}-${card.login}.${ext}`;
}

function saveBlob(blob: Blob, name: string): void {
  const url = URL.createObjectURL(blob);
  const link = document.createElement('a');
  link.href = url;
  link.download = name;
  document.body.append(link);
  link.click();
  link.remove();
  URL.revokeObjectURL(url);
}

async function toDataUrl(blob: Blob): Promise<string> {
  return new Promise((resolve, reject) => {
    const reader = new FileReader();
    reader.onload = () => resolve(String(reader.result));
    reader.onerror = () => reject(new Error('avatar'));
    reader.readAsDataURL(blob);
  });
}

export const ContributorCards: React.FC<{ edition?: CardEdition }> = ({
  edition = bundledEdition,
}) => {
  const [login, setLogin] = useState(readLogin);
  const [query, setQuery] = useState(readLogin);
  const [avatar, setAvatar] = useState<{ id: number; href: string | null } | null>(null);
  const [notice, setNotice] = useState<string | null>(null);
  const card =
    edition.cards.find((item) => item.login.toLowerCase() === query.trim().toLowerCase()) ?? null;

  useEffect(() => {
    if (!card?.avatarUrl) return undefined;
    const controller = new AbortController();
    const id = card.id;
    const avatarUrl = card.avatarUrl;
    void fetch(avatarUrl, { signal: controller.signal })
      .then((response) => (response.ok ? response.blob() : null))
      .then((blob) => (blob ? toDataUrl(blob) : null))
      .then((href) => {
        if (!controller.signal.aborted) setAvatar({ id, href });
      })
      .catch(() => {
        if (!controller.signal.aborted) setAvatar({ id, href: null });
      });
    return () => controller.abort();
  }, [card]);

  const avatarHref = card && avatar?.id === card.id ? avatar.href : null;
  const standalone = card ? renderCardSvg(card, { avatarHref, standalone: true }) : '';
  const preview = card ? renderCardSvg(card, { avatarHref }) : '';

  const onSubmit = (event: React.FormEvent) => {
    event.preventDefault();
    const next = login.trim().replace(/^@/, '');
    setLogin(next);
    setQuery(next);
    writeLogin(next);
    setNotice(null);
  };

  const copy = async () => {
    if (!standalone) return;
    try {
      const png = await rasterizeSvgToPng(standalone);
      await navigator.clipboard.write([new ClipboardItem({ 'image/png': png })]);
      setNotice(t('ui.chat-settings.contributor-cards-copied'));
    } catch {
      setNotice(t('ui.chat-settings.contributor-cards-copy-failed'));
    }
  };

  const downloadPng = async () => {
    if (!card || !standalone) return;
    saveBlob(await rasterizeSvgToPng(standalone), fileName(card, 'png'));
  };

  return (
    <section className={styles.section} data-testid="contributor-cards">
      <h2 className={styles.title}>{t('ui.chat-settings.contributor-cards-title')}</h2>
      <p className={styles.intro}>{t('ui.chat-settings.contributor-cards-intro')}</p>
      <form className={styles.lookup} onSubmit={onSubmit}>
        <FormField label={t('ui.chat-settings.contributor-cards-login')} className={styles.field}>
          <Input
            size="sm"
            value={login}
            autoComplete="username"
            spellCheck={false}
            data-testid="contributor-cards-login"
            onChange={(event) => setLogin(event.target.value)}
          />
        </FormField>
        <Button type="submit" size="sm" variant="primary" data-testid="contributor-cards-view">
          {t('ui.chat-settings.contributor-cards-view')}
        </Button>
      </form>
      <p className={styles.meta}>
        {t(
          'ui.chat-settings.contributor-cards-snapshot',
          String(edition.editionYear),
          String(edition.cards.length),
          edition.generatedAt.slice(0, 10),
        )}
      </p>
      {edition.permissions === 'unavailable' ? (
        <p className={styles.status}>{t('ui.chat-settings.contributor-cards-permissions')}</p>
      ) : null}
      {edition.cards.length === 0 ? (
        <p className={styles.status}>{t('ui.chat-settings.contributor-cards-empty')}</p>
      ) : null}
      {query && !card ? (
        <p className={styles.status} role="status" data-testid="contributor-cards-missing">
          {t('ui.chat-settings.contributor-cards-not-found')}
        </p>
      ) : null}
      {notice ? (
        <p className={styles.status} role="status" data-testid="contributor-cards-notice">
          {notice}
        </p>
      ) : null}
      {card ? (
        <>
          <div
            className={styles.preview}
            role="img"
            aria-label={t('ui.chat-settings.contributor-cards-preview', card.displayName)}
            data-testid="contributor-cards-preview"
            dangerouslySetInnerHTML={{ __html: preview }}
          />
          <div className={styles.actions}>
            <Button
              type="button"
              size="sm"
              data-testid="contributor-cards-png"
              onClick={() => void downloadPng()}
            >
              {t('ui.chat-settings.contributor-cards-download-png')}
            </Button>
            <Button
              type="button"
              size="sm"
              data-testid="contributor-cards-svg"
              onClick={() =>
                saveBlob(
                  new Blob([standalone], { type: 'image/svg+xml;charset=utf-8' }),
                  fileName(card, 'svg'),
                )
              }
            >
              {t('ui.chat-settings.contributor-cards-download-svg')}
            </Button>
            <Button
              type="button"
              size="sm"
              data-testid="contributor-cards-copy"
              onClick={() => void copy()}
            >
              {t('ui.chat-settings.contributor-cards-copy')}
            </Button>
          </div>
        </>
      ) : null}
      {edition.cards.length > 0 ? (
        <>
          <h3 className={styles.wallTitle}>{t('ui.chat-settings.contributor-cards-wall')}</h3>
          <ul className={styles.wall}>
            {edition.cards.map((item) => (
              <li key={item.id}>
                <Button
                  type="button"
                  size="sm"
                  className={styles.person}
                  aria-pressed={card?.id === item.id}
                  onClick={() => {
                    setLogin(item.login);
                    setQuery(item.login);
                    writeLogin(item.login);
                    setNotice(null);
                  }}
                >
                  <span>{item.displayName}</span>
                  <span className={styles.handle}>@{item.login}</span>
                </Button>
              </li>
            ))}
          </ul>
        </>
      ) : null}
    </section>
  );
};
