/**
 * 导出对话弹窗：选择 Markdown / JSON 格式及附加信息开关。
 */
import { Button, Icon, Modal, t, useLocale } from '@nomi-ai/ui';
import {
  IconBraces as Braces,
  IconCheck as Check,
  IconFileText as FileText,
} from '@tabler/icons-react';
import type { TablerIcon as IconGlyph } from '@tabler/icons-react';
import React, { useState } from 'react';

import type { ExportFormat, ExportOptions } from '../../services/exportConversation';

import styles from './index.module.css';

const PREFS_KEY = 'ai-chat:export:prefs';

interface ExportPrefs {
  format: ExportFormat;
  includeTrace: boolean;
  includeMeta: boolean;
}

const DEFAULT_PREFS: ExportPrefs = {
  format: 'md',
  includeTrace: false,
  includeMeta: true,
};

function readPrefs(): ExportPrefs {
  try {
    const raw = window.localStorage.getItem(PREFS_KEY);
    if (!raw) return DEFAULT_PREFS;
    const parsed = JSON.parse(raw) as Partial<ExportPrefs>;
    return {
      format: parsed.format === 'json' ? 'json' : 'md',
      includeTrace: Boolean(parsed.includeTrace),
      includeMeta: parsed.includeMeta !== false,
    };
  } catch {
    return DEFAULT_PREFS;
  }
}

function writePrefs(prefs: ExportPrefs): void {
  try {
    window.localStorage.setItem(PREFS_KEY, JSON.stringify(prefs));
  } catch {
    /* ignore */
  }
}

export const ExportConversationDialog: React.FC<{
  open: boolean;
  title: string;
  busy?: boolean;
  onConfirm: (opts: ExportOptions) => void;
  onClose: () => void;
}> = ({ open, title, busy = false, onConfirm, onClose }) => {
  useLocale();
  const [prefs, setPrefs] = useState<ExportPrefs>(readPrefs);

  if (!open) return null;

  const update = (patch: Partial<ExportPrefs>) => {
    setPrefs((prev) => {
      const next = { ...prev, ...patch };
      writePrefs(next);
      return next;
    });
  };

  const option = (fmt: ExportFormat, label: string, desc: string, icon: IconGlyph) => {
    const checked = prefs.format === fmt;
    return (
      <button
        key={fmt}
        type="button"
        role="radio"
        aria-checked={checked}
        className={styles.item}
        data-checked={checked || undefined}
        disabled={busy}
        data-testid={`export-format-${fmt}`}
        onClick={() => update({ format: fmt })}
      >
        <Icon icon={icon} size={18} />
        <span className={styles.itemText}>
          <span className={styles.itemTitle}>{label}</span>
          <span className={styles.itemDesc}>{desc}</span>
        </span>
        {checked ? (
          <span className={styles.check}>
            <Icon icon={Check} size={14} />
          </span>
        ) : null}
      </button>
    );
  };

  return (
    <Modal
      open
      onClose={busy ? () => undefined : onClose}
      title={t('ui.cli-monitor.export-conversation')}
      data-testid="export-conversation-dialog"
      footer={
        <div className={styles.actions}>
          <Button variant="ghost" onClick={onClose} disabled={busy}>
            {t('ui.foundation.cancel')}
          </Button>
          <Button
            variant="primary"
            onClick={() => onConfirm(prefs)}
            disabled={busy}
            data-testid="export-confirm"
          >
            {busy ? t('ui.cli-monitor.exporting') : t('ui.knowledge-local.export')}
          </Button>
        </div>
      }
    >
      <p className={styles.hint}>{t('ui.cli-monitor.export-conversation-hint', title)}</p>
      <div className={styles.label}>{t('ui.cli-monitor.export-format')}</div>
      <div
        className={styles.list}
        role="radiogroup"
        aria-label={t('ui.cli-monitor.export-format')}
        data-testid="export-formats"
      >
        {option('md', 'Markdown (.md)', t('ui.cli-monitor.export-format-md-desc'), FileText)}
        {option('json', 'JSON (.json)', t('ui.cli-monitor.export-format-json-desc'), Braces)}
      </div>
      <div className={styles.options}>
        <label className={styles.optionRow}>
          <input
            type="checkbox"
            checked={prefs.includeTrace}
            disabled={busy}
            data-testid="export-include-trace"
            onChange={(e) => update({ includeTrace: e.target.checked })}
          />
          <span>{t('ui.cli-monitor.export-include-trace')}</span>
        </label>
        <label className={styles.optionRow}>
          <input
            type="checkbox"
            checked={prefs.includeMeta}
            disabled={busy}
            data-testid="export-include-meta"
            onChange={(e) => update({ includeMeta: e.target.checked })}
          />
          <span>{t('ui.cli-monitor.export-include-meta')}</span>
        </label>
      </div>
    </Modal>
  );
};
