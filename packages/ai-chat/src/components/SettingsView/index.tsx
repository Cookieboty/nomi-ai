/**
 * 统一设置页（参考 Codex app 的 Settings：左侧分区导航，右侧内容）。
 * 各分区直接复用原有面板，通过 ModalHostContext 以「内嵌」方式渲染，功能与 test id 不变。
 */
import { Button, Icon, SettingRow, SettingsGroup, t } from '@nomi-ai/ui';
import { ModalHostContext } from '@nomi-ai/ui';
import { IconBulb as Lightbulb } from '@tabler/icons-react';
import React, { Suspense, useEffect, useMemo, useState } from 'react';

import { setProviderEndpoint } from '../../services/chatPrefs';
import { isCliKind } from '../../services/cliSource';
import { AiSettingsSection } from '../AiSettingsSection';
import { AppIcon } from '../AppIcons';
import { ConnectionsPanel, ExtensionsPanel, QualityPanel, UsagePanel } from '../lazyPanels';
import { onboardingClient } from '../Onboarding/client';
import { RestartUpdateButton } from '../RestartUpdateButton';

import { AboutSection } from './AboutSection';
import { AppIconSettings } from './AppIconSettings';
import { ComputerSection } from './ComputerSection';
import { ConversationFontSizeSettings } from './ConversationFontSizeSettings';
import { ExperimentalSection } from './ExperimentalSection';
import { GeneralHero } from './GeneralHero';
import styles from './index.module.css';
import { IslandSettings } from './IslandSettings';
import { KnowledgeSection } from './KnowledgeSection';
import { LanguageSettings } from './LanguageSettings';
import { MascotRendererSettings } from './MascotRendererSettings';
import { MascotSizeSettings } from './MascotSizeSettings';
import { NomiSection } from './NomiSection';
import { PrivacySection } from './PrivacySection';
import { SECTION_HELP } from './sectionHelp';
import { SectionPage } from './SectionPage';
import {
  DEV_SECTIONS,
  normalizeSettingsTarget,
  resolveUsageSubTab,
  SECTION_TABS,
  SETTINGS_NAV_GROUPS,
  SETTINGS_SECTIONS,
  tabOf as pickTab,
  type SettingsSection,
  type SettingsSectionInput,
  type SettingsTab,
} from './sections';
import { ShortcutSettings } from './ShortcutSettings';
import { StartupSettings } from './StartupSettings';
import { ThemeSettings } from './ThemeSettings';
import { TranscriptViewSettings } from './TranscriptViewSettings';
import { VoiceSection } from './VoiceSection';

export { SETTINGS_NAV_GROUPS, SETTINGS_SECTIONS, type SettingsSection, type SettingsTab };

/**
 * 调试页只在开发版：生产构建里 import.meta.env.DEV 是常量 false，这个动态 import 连同 DebugSection 整段被去掉；
 * 就算分区被记成了 debug（开发时留下的），打包版也什么都不渲染
 */
const DebugSection = import.meta.env.DEV
  ? React.lazy(() => import('./DebugSection').then((m) => ({ default: m.DebugSection })))
  : null;

interface Props {
  section: SettingsSectionInput;
  onSection: (s: SettingsSection) => void;
  onClose: () => void;
  /**
   * 深链接指定的标签（如从快速视图抽屉「在设置中打开」跳到「知识与记忆 → 长期记忆」）。
   * 每次新建一个对象表示一次新的跳转；不传则用各分区的第一个标签。
   */
  deepLink?: { tab?: SettingsTab };
  /** 左侧导航收起成图标（与对话侧栏同一个状态：标题栏按钮 / Ctrl+B 切换） */
  collapsed?: boolean;
}

type TabState = Partial<Record<keyof typeof SECTION_TABS, string>>;

export const SettingsView: React.FC<Props> = ({
  section: rawSection,
  onSection,
  onClose,
  deepLink,
  collapsed = false,
}) => {
  const normalized = normalizeSettingsTarget(rawSection, deepLink?.tab);
  const section = normalized.section;
  const linkTab = normalized.tab;

  // 宽分区（不显示右侧说明栏）的页头「说明」是否展开
  const [helpOpen, setHelpOpen] = useState(false);
  // 有标签页的分区各自记住当前标签（离开设置页后重置）
  const [tabs, setTabs] = useState<TabState>(() =>
    linkTab && section in SECTION_TABS ? { [section]: linkTab } : {},
  );
  const initialUsageSub = resolveUsageSubTab(deepLink?.tab);
  const [qualitySubTab, setQualitySubTab] = useState<'compare' | 'trend' | 'requests'>(
    initialUsageSub.qualityTab ?? 'compare',
  );
  const [configSubTab, setConfigSubTab] = useState<'budget' | 'pricing'>(
    initialUsageSub.configTab ?? 'budget',
  );
  // 新的深链接或旧分区重定向：在渲染期同步到对应分区的标签
  const [seenLink, setSeenLink] = useState(deepLink);
  const [seenRawSection, setSeenRawSection] = useState(rawSection);
  if (deepLink !== seenLink || rawSection !== seenRawSection) {
    setSeenLink(deepLink);
    setSeenRawSection(rawSection);
    if (linkTab && section in SECTION_TABS) setTabs((p) => ({ ...p, [section]: linkTab }));
    if (section === 'usage') {
      const sub = resolveUsageSubTab(deepLink?.tab);
      if (sub.qualityTab) setQualitySubTab(sub.qualityTab);
      if (sub.configTab) setConfigSubTab(sub.configTab);
    }
  }
  const tabOf = <S extends keyof typeof SECTION_TABS>(s: S) =>
    pickTab(s, tabs[s]) ?? (SECTION_TABS[s][0].id as (typeof SECTION_TABS)[S][number]['id']);
  const setTab = (s: keyof typeof SECTION_TABS, tab: string) =>
    setTabs((p) => ({ ...p, [s]: tab }));
  /** 站内跳转：可同时指定目标分区的标签 */
  const go = (s: SettingsSection, tab?: SettingsTab) => {
    if (tab && s in SECTION_TABS) setTab(s as keyof typeof SECTION_TABS, tab);
    onSection(s);
  };
  // 每个分区都有统一页头（标题 + 说明），内嵌面板自己的标题只留给读屏
  const inline = useMemo(() => ({ mode: 'inline' as const, hideTitle: true }), []);
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      // 子对话框打开时 Esc 交给它
      if (e.key === 'Escape' && !document.querySelector('.cd-modal-overlay')) onClose();
    };
    window.addEventListener('keydown', onKey);
    return () => window.removeEventListener('keydown', onKey);
  }, [onClose]);

  const noop = () => undefined;
  const current = SETTINGS_SECTIONS.find((s) => s.id === section) ?? SETTINGS_SECTIONS[0]!;
  // 右侧「配置说明」：通用 / 关于没有
  const help =
    section === 'general' || section === 'about' || section === 'debug'
      ? null
      : SECTION_HELP[section];
  const body = (() => {
    switch (section) {
      case 'general': {
        const g = tabOf('general');
        return (
          <SectionPage
            testId="settings-general-page"
            tabsLabel="ui.chat-settings.general-sections"
            tabs={SECTION_TABS.general}
            value={g}
            onChange={(x) => setTab('general', x)}
          >
            {g === 'basics' && (
              <div className={`${styles.groups} ${styles.generalGroups}`}>
                <GeneralHero onOpenAbout={() => onSection('about')} />
                <SettingsGroup
                  title={t('ui.chat-settings.appearance')}
                  description={t(
                    'ui.chat-settings.theme-layout-app-icon-and-chat-background-applied',
                  )}
                  id="settings-appearance"
                  data-testid="settings-appearance"
                >
                  <ThemeSettings />
                  <ConversationFontSizeSettings />
                  <TranscriptViewSettings />
                  <AppIconSettings />
                </SettingsGroup>
                <StartupSettings
                  language={<LanguageSettings />}
                  mascotSize={(shown) => (
                    <>
                      <MascotSizeSettings disabled={!shown} />
                      <MascotRendererSettings disabled={!shown} />
                    </>
                  )}
                  footer={
                    <SettingRow
                      data-testid="settings-onboarding"
                      title={t('ui.mascot-theme.getting-started-guide')}
                      description={t(
                        'ui.chat-settings.go-through-it-again-language-theme-startup-layout',
                      )}
                    >
                      <Button
                        type="button"
                        variant="secondary"
                        size="sm"
                        data-testid="settings-reopen-onboarding"
                        onClick={() => {
                          onClose();
                          void onboardingClient.reopen();
                        }}
                      >
                        {t('ui.chat-settings.reopen')}
                      </Button>
                    </SettingRow>
                  }
                />
              </div>
            )}
            {g === 'shortcuts' && <ShortcutSettings />}
            {g === 'voice' && <VoiceSection />}
            {g === 'notify' && <IslandSettings />}
          </SectionPage>
        );
      }
      case 'nomi':
        return (
          <NomiSection
            tab={tabOf('nomi')}
            onTab={(x) => setTab('nomi', x)}
            onOpenRouting={() => go('ai', 'routing')}
          />
        );
      case 'ai':
        return (
          <AiSettingsSection
            tab={tabOf('ai')}
            onTab={(x) => setTab('ai', x)}
            onClose={onClose}
            go={go}
          />
        );
      case 'usage': {
        const u = tabOf('usage');
        return (
          <SectionPage
            testId="settings-usage-page"
            tabsLabel="ui.chat-settings.usage-and-analytics-sections"
            tabs={SECTION_TABS.usage}
            value={u}
            onChange={(x) => setTab('usage', x)}
          >
            {u === 'quality' ? (
              <QualityPanel
                tab={qualitySubTab}
                onTab={setQualitySubTab}
                onOpenPrivacy={() => go('privacy', 'data')}
              />
            ) : (
              <UsagePanel
                activeTab={u}
                configSubTab={configSubTab}
                onConfigSubTab={setConfigSubTab}
                onTabChange={(next) => setTab('usage', next)}
                onOpenRequests={() => {
                  setQualitySubTab('requests');
                  setTab('usage', 'quality');
                }}
                onOpenAgentAccount={(kind) => {
                  if (isCliKind(kind)) setProviderEndpoint(kind);
                  go('ai', 'assistants');
                }}
              />
            )}
          </SectionPage>
        );
      }
      case 'knowledge':
        return <KnowledgeSection tab={tabOf('knowledge')} onTab={(x) => setTab('knowledge', x)} />;
      case 'ext':
        return <ExtensionsPanel isVisible onClose={noop} />;
      case 'computer':
        return <ComputerSection tab={tabOf('computer')} onTab={(x) => setTab('computer', x)} />;
      case 'connections':
        return <ConnectionsPanel onOpenExtensions={() => go('ext')} />;
      case 'privacy':
        return (
          <PrivacySection tab={tabOf('privacy')} onTab={(x) => setTab('privacy', x)} go={go} />
        );
      case 'experimental':
        return <ExperimentalSection />;
      case 'about':
        return <AboutSection />;
      case 'debug':
        return DEV_SECTIONS && DebugSection ? (
          <Suspense fallback={null}>
            <DebugSection />
          </Suspense>
        ) : null;
    }
  })();

  return (
    <div className={styles.settings} data-testid="settings-view">
      <nav
        className={styles.nav}
        data-collapsed={collapsed || undefined}
        aria-label={t('ui.chat-settings.settings-sections')}
        data-testid="settings-nav"
      >
        {SETTINGS_NAV_GROUPS.map((group, gi) => (
          <div key={gi} className={styles.navSection}>
            {group
              .map((id) => SETTINGS_SECTIONS.find((x) => x.id === id)!)
              .map((s) => (
                <button
                  key={s.id}
                  type="button"
                  className={`${styles.navItem} ${s.id === section ? styles.navActive : ''}`}
                  aria-current={s.id === section ? 'page' : undefined}
                  onClick={() => onSection(s.id)}
                  data-testid={`settings-nav-${s.id}`}
                  aria-label={collapsed ? t(s.label) : undefined}
                >
                  <span className={styles.navIcon}>
                    <AppIcon icon={s.icon} size="nav" />
                  </span>
                  <span className={styles.navLabel}>{t(s.label)}</span>
                </button>
              ))}
          </div>
        ))}
        <RestartUpdateButton placement="settings-nav" collapsed={collapsed} />
      </nav>
      <main className={styles.content} aria-label={t(current.label)}>
        <div className={styles.inner}>
          <header className={styles.pageHead} data-testid="settings-page-head">
            <span className={styles.pageBadge} aria-hidden="true">
              <AppIcon icon={current.icon} size={22} />
            </span>
            <div className={styles.pageHeadText}>
              <h1 className={styles.pageTitle} data-testid="settings-section-title">
                {t(current.label)}
              </h1>
              <p className={styles.pageIntro}>{t(current.intro)}</p>
            </div>
            {current.wide && help && (
              <button
                type="button"
                className={styles.helpToggle}
                aria-expanded={helpOpen}
                aria-controls="settings-help-inline"
                onClick={() => setHelpOpen((o) => !o)}
                data-testid="settings-help-toggle"
              >
                <Icon icon={Lightbulb} size={14} />
                {t('ui.chat-settings.about')}
              </button>
            )}
          </header>
          {current.wide && helpOpen && help && (
            <aside
              id="settings-help-inline"
              className={styles.helpInline}
              aria-label={t('ui.chat-settings.about-these-settings')}
              data-testid="settings-help-inline"
            >
              <ul className={styles.helpList}>
                {help.map((h) => (
                  <li key={h.title} className={styles.helpItem}>
                    <span className={styles.helpIcon} aria-hidden="true">
                      <Icon icon={h.icon} size={15} />
                    </span>
                    <span>
                      <span className={styles.helpItemTitle}>{t(h.title)}</span>
                      <span className={styles.helpDesc}>{t(h.desc)}</span>
                    </span>
                  </li>
                ))}
              </ul>
            </aside>
          )}
          <div className={styles.columns}>
            <div
              // 宽分区、或没有右侧说明栏的分区（通用、关于…）：用满内容区，不在右边空出说明栏的位置
              className={
                current.wide || !help ? `${styles.mainCol} ${styles.mainColWide}` : styles.mainCol
              }
              data-testid="settings-main-col"
            >
              <ModalHostContext.Provider value={inline}>{body}</ModalHostContext.Provider>
            </div>
            {help && !current.wide && (
              <aside
                className={styles.help}
                aria-label={t('ui.chat-settings.about-these-settings')}
                data-testid="settings-help"
              >
                <h2 className={styles.helpTitle}>
                  <Icon icon={Lightbulb} size={16} />
                  {t('ui.chat-settings.about-these-settings')}
                </h2>
                <ul className={styles.helpList}>
                  {help.map((h) => (
                    <li key={h.title} className={styles.helpItem}>
                      <span className={styles.helpIcon} aria-hidden="true">
                        <Icon icon={h.icon} size={15} />
                      </span>
                      <span>
                        <span className={styles.helpItemTitle}>{t(h.title)}</span>
                        <span className={styles.helpDesc}>{t(h.desc)}</span>
                      </span>
                    </li>
                  ))}
                </ul>
              </aside>
            )}
          </div>
        </div>
      </main>
    </div>
  );
};
