import { t } from '@nomi-ai/ui';

import { confirmDialog } from '../components/ConfirmDialog';

import { harnessClient } from './harnessClient';

export interface CheckpointRestoreTarget {
  scopeId: string;
  turnId: string;
  cwd?: string;
  projectId?: string;
}

/**
 * Inspects the workspace checkpoint before a user turn, previews modified/added files,
 * and asks for explicit confirmation via the unified app modal before restoring.
 */
export async function confirmRestoreCheckpoint(target: CheckpointRestoreTarget): Promise<boolean> {
  const status = await harnessClient.checkpointStatus(target).catch(() => null);
  if (!status || !status.available) {
    await confirmDialog({
      title: t('ui.usage-tools.restore-checkpoint'),
      message: t('ui.usage-tools.checkpoint-unavailable'),
    });
    return false;
  }
  if (status.changedCount <= 0) {
    await confirmDialog({
      title: t('ui.usage-tools.restore-checkpoint'),
      message: t('ui.usage-tools.checkpoint-no-changes'),
    });
    return false;
  }
  const preview = status.files.slice(0, 5).join(', ');
  const suffix = status.files.length > 5 ? ` … (+${status.files.length - 5})` : '';
  const ok = await confirmDialog({
    title: t('ui.usage-tools.restore-checkpoint-title'),
    message: t('ui.usage-tools.restore-checkpoint-confirm', status.changedCount, preview + suffix),
    confirmLabel: t('ui.usage-tools.restore-checkpoint-action'),
    danger: true,
  });
  if (!ok) return false;
  const res = await harnessClient.checkpointRestore(target);
  if (!res.ok) {
    await confirmDialog({
      title: t('ui.usage-tools.restore-checkpoint'),
      message: res.error ?? t('ui.usage-tools.checkpoint-unavailable'),
    });
    return false;
  }
  return true;
}
