/**
 * 设置 → 隐私与权限：
 * 「隐私与数据」= 数据只在本机的说明 + 管理 / 导出 / 清除的快捷入口（第一个标签）；
 * 「外发保护」= 发给第三方供应商之前对密钥的处理（docs/development/security.md，数据流向而不是数据存放）；
 * 「桌面权限」= 文件夹授权、工具权限、云端与仅本地开关与操作记录（桌面能力面板）；
 * 「数据导出」= 把本机数据打成 zip；
 * 「手机」= 允许手机经局域网连接、配对新手机与已配对设备的撤销（docs/design/mobile-control-plane.md）。
 */
import { Button, SettingRow, SettingsGroup, Switch, t } from '@nomi-ai/ui';
import React, { useSyncExternalStore } from 'react';

import { useAiChatActions } from '../../contexts/aiChatStore';
import { getSmartTitle, setSmartTitle, subscribeSmartTitle } from '../../services/chatPrefs';
import { confirmDialog } from '../ConfirmDialog';
import { LocalPanel } from '../lazyPanels';

import { DiagnosticsSettings } from './DiagnosticsSettings';
import styles from './index.module.css';
import { MobileCpSettings } from './MobileCpSettings';
import { PrivacyModeSettings } from './PrivacyModeSettings';
import { SectionPage } from './SectionPage';
import { SECTION_TABS, type PrivacyTab, type SettingsSection, type SettingsTab } from './sections';

const noop = () => undefined;

/** 新对话用模型起标题：会把第一条消息再发给当前聊天模型一次（报告 2.1.1：要能关） */
const SmartTitleRow: React.FC = () => {
  const on = useSyncExternalStore(subscribeSmartTitle, getSmartTitle, getSmartTitle);
  return (
    <SettingRow
      title={t('ui.chat-settings.smart-chat-titles')}
      description={t('ui.chat-settings.smart-chat-titles-desc')}
    >
      <Switch
        checked={on}
        onChange={setSmartTitle}
        aria-label={t('ui.chat-settings.smart-chat-titles')}
        data-testid="smart-title-switch"
      />
    </SettingRow>
  );
};

export const PrivacySection: React.FC<{
  tab: PrivacyTab;
  onTab: (tab: PrivacyTab) => void;
  /** 跳到别的分区（可带标签） */
  go: (section: SettingsSection, tab?: SettingsTab) => void;
}> = ({ tab, onTab, go }) => {
  const { actions } = useAiChatActions();
  return (
    <SectionPage
      testId="settings-privacy-page"
      tabsLabel="ui.chat-settings.privacy-and-permissions-sections"
      tabs={SECTION_TABS.privacy}
      value={tab}
      onChange={onTab}
    >
      {tab === 'data' ? (
        <div className={styles.groups} data-testid="settings-privacy">
          <SettingsGroup
            title={t('ui.knowledge-local.your-data-stays-on-this-device')}
            description={t('ui.knowledge-local.nomi-doesn-t-sync-to-the-cloud-jump')}
          >
            <SettingRow
              title={t('ui.knowledge-local.chats-and-memory')}
              description={t('ui.knowledge-local.chats-memories-and-the-knowledge-base-index-are')}
            >
              <Button size="sm" onClick={() => go('knowledge', 'memory')}>
                {t('ui.chat-settings.manage-memory')}
              </Button>
            </SettingRow>
            <SettingRow
              title={t('ui.chat-settings.outbound-protection')}
              description={t(
                'ui.chat-settings.keys-in-chats-files-and-command-output-become-placeholders',
              )}
            >
              <Button size="sm" data-testid="privacy-go-outbound" onClick={() => onTab('outbound')}>
                {t('ui.mascot-theme.go-to-settings')}
              </Button>
            </SettingRow>
            <SmartTitleRow />
            <SettingRow
              title={t('ui.knowledge-local.desktop-files')}
              description={t('ui.knowledge-local.each-folder-must-be-authorized-every-action-is')}
            >
              <Button
                size="sm"
                data-testid="privacy-go-nomi-tools"
                onClick={() => go('nomi', 'tools')}
              >
                {t('ui.chat-settings.folder-grants-activity-log')}
              </Button>
            </SettingRow>
            <SettingRow
              title={t('ui.usage-tools.usage-cost')}
              description={t('ui.usage-tools.token-usage-and-cost-statistics-stay-on-this')}
            >
              <Button size="sm" data-testid="privacy-usage" onClick={() => go('usage')}>
                {t('ui.usage-tools.usage-privacy-settings')}
              </Button>
            </SettingRow>
            <SettingRow
              title={t('ui.providers-schedule.coding-agents')}
              description={t('ui.chat-settings.coding-agent-progress-only-reads-local-logs-status')}
            />
          </SettingsGroup>
          <SettingsGroup title={t('ui.knowledge-local.export-clear')}>
            <SettingRow
              title={t('ui.chat-settings.export-local-data')}
              description={t('ui.knowledge-local.pack-chats-memories-schedules-and-more-into-a')}
            >
              <Button size="sm" data-testid="privacy-export" onClick={() => onTab('export')}>
                {t('ui.knowledge-local.export')}
              </Button>
            </SettingRow>
            <SettingRow
              title={t('ui.chat-settings.clear-current-conversation')}
              description={t('ui.knowledge-local.deletes-only-the-current-chat-s-messages-other')}
            >
              <Button
                size="sm"
                variant="danger"
                data-testid="privacy-clear-chat"
                onClick={async () => {
                  if (
                    await confirmDialog({
                      message: t(
                        'ui.chat-settings.clear-messages-in-the-current-conversation-other-conversations',
                      ),
                      danger: true,
                    })
                  )
                    void actions.clearChatHistory();
                }}
              >
                {t('ui.knowledge-local.clear')}
              </Button>
            </SettingRow>
          </SettingsGroup>
          <DiagnosticsSettings />
        </div>
      ) : tab === 'outbound' ? (
        <div className={styles.groups} data-testid="settings-outbound">
          <PrivacyModeSettings />
        </div>
      ) : tab === 'phone' ? (
        <div className={styles.groups} data-testid="settings-phone">
          <MobileCpSettings />
        </div>
      ) : (
        <LocalPanel key="export" isVisible onClose={noop} tabs={['export']} />
      )}
    </SectionPage>
  );
};
