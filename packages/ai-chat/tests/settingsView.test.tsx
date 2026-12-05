// @vitest-environment happy-dom
import { ModalHostContext, Modal, t } from '@nomi-ai/ui';
import { act, cleanup, fireEvent, render, waitFor, within } from '@testing-library/react';
import { useState } from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { resetConfirmDialogForTest } from '../src/components/ConfirmDialog';
import {
  SettingsView,
  SETTINGS_NAV_GROUPS,
  SETTINGS_SECTIONS,
  type SettingsSection,
  type SettingsTab,
} from '../src/components/SettingsView';
import {
  normalizeSettingsTarget,
  type SettingsSectionInput,
} from '../src/components/SettingsView/sections';
import { AiChatContextProvider } from '../src/contexts/AiChatContext';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

afterEach(() => {
  resetConfirmDialogForTest();
  cleanup();
  // 没装假内核（或装过后重置）时 hasTransport() 为 false，用例走本地退路；别让上一个用例的假内核漏到下一个
  resetFakeApi();
});

/** 手机控制面（设置 → 隐私与权限 → 手机）的初始状态：默认关闭，只在本机回环上监听 */
const offState = {
  enabled: false,
  listening: true,
  address: '127.0.0.1:4711',
  lanAddresses: [],
  pairingOpen: false,
  pairingSecs: 0,
  devices: [],
};

const Harness = ({
  onClose,
  start = 'privacy',
  deepLink,
}: {
  onClose: () => void;
  start?: SettingsSectionInput;
  deepLink?: { tab?: SettingsTab };
}) => {
  const [s, setS] = useState<SettingsSection>(() => normalizeSettingsTarget(start).section);
  return (
    <AiChatContextProvider>
      <SettingsView section={s} onSection={setS} onClose={onClose} deepLink={deepLink} />
    </AiChatContextProvider>
  );
};

describe('SettingsView', () => {
  it('nav groups list every section exactly once, in section order', () => {
    expect(SETTINGS_NAV_GROUPS.flat()).toEqual(SETTINGS_SECTIONS.map((s) => s.id));
  });

  it('lists every section and switches between them; Esc returns to chat', () => {
    const onClose = vi.fn();
    const { getByTestId } = render(<Harness onClose={onClose} />);
    for (const s of SETTINGS_SECTIONS) expect(getByTestId(`settings-nav-${s.id}`)).toBeTruthy();
    expect(SETTINGS_SECTIONS.map((s) => s.label)).toContain('ui.chat-settings.usage-and-analytics');
    expect(getByTestId('settings-privacy')).toBeTruthy();
    fireEvent.click(getByTestId('settings-nav-general'));
    expect(getByTestId('settings-nav-general').getAttribute('aria-current')).toBe('page');
    fireEvent.keyDown(window, { key: 'Escape' });
    expect(onClose).toHaveBeenCalled();
  });
});

describe('SettingsView 导航收起（跟随对话侧栏）', () => {
  it('收起时只留图标：文字隐藏、按钮带名称，仍可切换分区', () => {
    const onSection = vi.fn();
    const r = render(
      <AiChatContextProvider>
        <SettingsView section="general" onSection={onSection} onClose={() => undefined} collapsed />
      </AiChatContextProvider>,
    );
    expect(r.getByTestId('settings-nav').getAttribute('data-collapsed')).toBe('true');
    const ai = r.getByTestId('settings-nav-ai');
    expect(ai.getAttribute('aria-label')).toBe('模型与 Agents');
    expect(ai.getAttribute('title')).toBeNull();
    fireEvent.click(ai);
    expect(onSection).toHaveBeenCalledWith('ai');
    cleanup();
    const open = render(
      <AiChatContextProvider>
        <SettingsView section="general" onSection={onSection} onClose={() => undefined} />
      </AiChatContextProvider>,
    );
    expect(open.getByTestId('settings-nav').getAttribute('data-collapsed')).toBeNull();
    expect(open.getByTestId('settings-nav-ai').getAttribute('aria-label')).toBeNull();
  });
});

describe('SettingsView 合并后的标签页分区', () => {
  const tabs = (r: ReturnType<typeof render>, page: string) =>
    r.getByTestId(`${page}-tabs`).querySelectorAll('[role="tab"]');

  it('隐私与权限：默认「隐私与数据」，方向键切换且 aria 状态正确；桌面权限入口跳到「Nomi」', () => {
    const r = render(<Harness onClose={() => undefined} />);
    const page = 'settings-privacy-page';
    // 三个标签：隐私与数据 / 外发保护 / 数据导出
    expect(tabs(r, page)).toHaveLength(3);
    expect(r.getByTestId(`${page}-tab-data`).getAttribute('aria-selected')).toBe('true');
    expect(r.getByTestId('settings-privacy')).toBeTruthy();
    // 方向键循环并移动焦点：隐私与数据 → 外发保护 → 数据导出 → 回到隐私与数据
    fireEvent.keyDown(r.getByTestId(`${page}-tabs`), { key: 'ArrowRight' });
    fireEvent.keyDown(r.getByTestId(`${page}-tabs`), { key: 'ArrowRight' });
    expect(r.getByTestId(`${page}-tab-export`).getAttribute('aria-selected')).toBe('true');
    fireEvent.keyDown(r.getByTestId(`${page}-tabs`), { key: 'ArrowRight' });
    expect(r.getByTestId(`${page}-tab-data`).getAttribute('aria-selected')).toBe('true');
    expect(document.activeElement).toBe(r.getByTestId(`${page}-tab-data`));
    // tab 与 tabpanel 互相关联
    const panel = r.getByTestId(`${page}-panel`);
    expect(panel.getAttribute('role')).toBe('tabpanel');
    expect(r.getByTestId(`${page}-tab-data`).getAttribute('aria-controls')).toBe(panel.id);
    // 数据页里的「文件夹授权与操作记录」跳到「Nomi → 工具权限」
    fireEvent.click(r.getByTestId('privacy-go-nomi-tools'));
    expect(r.getByTestId('settings-nav-nomi').getAttribute('aria-current')).toBe('page');
    expect(r.getByTestId('settings-nomi-tab-tools').getAttribute('aria-selected')).toBe('true');
  });

  it('Nomi：默认「权限与委派」（精简委派摘要可直达任务与成本路由），还有「桌面权限」「已归档的对话」', () => {
    const r = render(<Harness onClose={() => undefined} start="nomi" />);
    const page = 'settings-nomi';
    expect(r.getByTestId(page).getAttribute('data-tab')).toBe('permissions');
    expect([...tabs(r, page)].map((x) => x.textContent)).toEqual([
      '权限与委派',
      '桌面权限',
      '已归档的对话',
    ]);
    fireEvent.click(r.getByTestId('nomi-open-routing'));
    expect(r.getByTestId('settings-nav-ai').getAttribute('aria-current')).toBe('page');
    expect(r.getByTestId('settings-ai-page').getAttribute('data-tab')).toBe('routing');
  });

  it('外发保护单独一个标签：数据页只留入口，点「去设置」切过去', () => {
    const r = render(<Harness onClose={() => undefined} />);
    const page = 'settings-privacy-page';
    expect(r.queryByTestId('settings-outbound')).toBeNull();
    fireEvent.click(r.getByTestId('privacy-go-outbound'));
    expect(r.getByTestId(`${page}-tab-outbound`).getAttribute('aria-selected')).toBe('true');
    expect(r.getByTestId('settings-outbound')).toBeTruthy();
    expect(r.queryByTestId('settings-privacy')).toBeNull();
  });

  it('实验性功能：直接显示手机连接（默认关），打开「允许手机连接」即确认接受实验性功能', async () => {
    let phoneEnabled = false;
    const setAllow = vi.fn((input: { allow: boolean }) => {
      phoneEnabled = input.allow;
      return { ...offState, enabled: phoneEnabled };
    });
    const getState = vi.fn(() => ({ ...offState, enabled: phoneEnabled }));
    installFakeApi({
      'mobileCp.state': getState,
      'mobileCp.setAllowPhone': setAllow,
      'updates.get': () => ({ status: 'idle', currentVersion: '1.1.1', autoCheck: true }),
    });
    try {
      const r = render(<Harness onClose={() => undefined} start="experimental" />);
      expect(r.getByTestId('settings-experimental')).toBeTruthy();
      expect(r.getByTestId('settings-phone')).toBeTruthy();
      expect(r.queryByTestId('experimental-enabled-switch')).toBeNull();
      expect(within(r.getByTestId('settings-phone')).queryByText(/诺米|Nomi/)).toBeNull();

      const allowSw = await r.findByTestId('mobile-allow-switch');
      await waitFor(() => expect(allowSw.hasAttribute('disabled')).toBe(false));
      expect(allowSw.getAttribute('aria-checked')).toBe('false');

      // 点击开启 → 弹出实验性功能与局域网监听确认框，点取消保持关闭
      fireEvent.click(allowSw);
      const cancelBtn = await waitFor(() => {
        const dialog = document.querySelector('[data-testid="confirm-dialog"]');
        expect(dialog?.textContent).toContain('实验性功能');
        const el = document.querySelector('[data-testid="confirm-dialog-cancel"]');
        expect(el).toBeTruthy();
        return el as HTMLElement;
      });
      fireEvent.click(cancelBtn);
      await waitFor(() =>
        expect(document.querySelector('[data-testid="confirm-dialog"]')).toBeNull(),
      );
      expect(allowSw.getAttribute('aria-checked')).toBe('false');
      expect(setAllow).not.toHaveBeenCalled();

      // 再次点击并确认 → 视为接受实验性功能并启用手机连接
      fireEvent.click(allowSw);
      const okBtn = await waitFor(() => {
        const el = document.querySelector('[data-testid="confirm-dialog-ok"]');
        expect(el).toBeTruthy();
        return el as HTMLElement;
      });
      fireEvent.click(okBtn);
      await waitFor(() => expect(setAllow).toHaveBeenCalledWith({ allow: true }));
      await waitFor(() => expect(allowSw.getAttribute('aria-checked')).toBe('true'));
    } finally {
      resetFakeApi();
    }
  });

  it('深链接标签：desktop / export / memory / schedule / providers / assistants / quality 分别落在对应标签，并兼容旧 models/coding/usage 与 privacy+phone', () => {
    const cases: Array<[SettingsSection, SettingsTab, string]> = [
      ['nomi', 'tools', 'settings-nomi'],
      ['nomi', 'archived', 'settings-nomi'],
      ['privacy', 'outbound', 'settings-privacy-page'],
      ['privacy', 'export', 'settings-privacy-page'],
      ['knowledge', 'memory', 'settings-knowledge'],
      ['knowledge', 'schedule', 'settings-knowledge'],
      ['general', 'notify', 'settings-general-page'],
      ['ai', 'providers', 'settings-ai-page'],
      ['ai', 'local', 'settings-ai-page'],
      ['ai', 'assistants', 'settings-ai-page'],
      ['usage', 'quality', 'settings-usage-page'],
    ];
    for (const [section, tab, page] of cases) {
      const r = render(<Harness onClose={() => undefined} start={section} deepLink={{ tab }} />);
      expect(r.getByTestId(`${page}-tab-${tab}`).getAttribute('aria-selected')).toBe('true');
      expect(r.getByTestId(page).getAttribute('data-tab')).toBe(tab);
      cleanup();
    }
    const legacyModels = render(
      <AiChatContextProvider>
        <SettingsView
          section="models"
          onSection={() => undefined}
          onClose={() => undefined}
          deepLink={{ tab: 'local' }}
        />
      </AiChatContextProvider>,
    );
    expect(legacyModels.getByTestId('settings-ai-page').getAttribute('data-tab')).toBe('local');
    expect(
      legacyModels.getByTestId('settings-ai-page-tab-local').getAttribute('aria-selected'),
    ).toBe('true');
    cleanup();
    const legacyCoding = render(
      <AiChatContextProvider>
        <SettingsView section="coding" onSection={() => undefined} onClose={() => undefined} />
      </AiChatContextProvider>,
    );
    expect(legacyCoding.getByTestId('settings-ai-page').getAttribute('data-tab')).toBe(
      'assistants',
    );
    expect(
      legacyCoding.getByTestId('settings-ai-page-tab-assistants').getAttribute('aria-selected'),
    ).toBe('true');
    cleanup();
    const legacyPhone = render(
      <AiChatContextProvider>
        <SettingsView
          section="privacy"
          onSection={() => undefined}
          onClose={() => undefined}
          deepLink={{ tab: 'phone' as SettingsTab }}
        />
      </AiChatContextProvider>,
    );
    expect(legacyPhone.getByTestId('settings-experimental')).toBeTruthy();
    cleanup();
    const legacyUsageReq = render(
      <AiChatContextProvider>
        <SettingsView
          section="usage"
          onSection={() => undefined}
          onClose={() => undefined}
          deepLink={{ tab: 'requests' as SettingsTab }}
        />
      </AiChatContextProvider>,
    );
    expect(legacyUsageReq.getByTestId('settings-usage-page').getAttribute('data-tab')).toBe(
      'quality',
    );
    cleanup();
  });

  it('模型与 Agents：五个标签，三方供应商与本地模型分开', () => {
    const r = render(<Harness onClose={() => undefined} start="ai" />);
    const page = 'settings-ai-page';
    expect([...tabs(r, page)].map((x) => x.textContent)).toEqual([
      '任务与成本路由',
      'Agents 与账号',
      '三方供应商',
      '本地模型',
      '监视与会话',
    ]);
    expect(r.getByTestId(page).getAttribute('data-tab')).toBe('routing');
  });

  it('知识与记忆：默认第一个标签，点击切换；日程是第三个标签', () => {
    const k = render(<Harness onClose={() => undefined} start="knowledge" />);
    expect(k.getByTestId('settings-knowledge').getAttribute('data-tab')).toBe('kb');
    fireEvent.click(k.getByTestId('settings-knowledge-tab-memory'));
    expect(k.getByTestId('settings-knowledge').getAttribute('data-tab')).toBe('memory');
    fireEvent.click(k.getByTestId('settings-knowledge-tab-schedule'));
    expect(k.getByTestId('settings-schedule')).toBeTruthy();
  });

  it('设置目录不再有「返回对话」入口；每个分区都有标题 + 说明', () => {
    const r = render(<Harness onClose={() => undefined} start="general" />);
    expect(r.queryByTestId('settings-brand')).toBeNull();
    expect(r.queryByTestId('settings-back')).toBeNull();
    expect(r.queryByTestId('settings-sidebar-foot')).toBeNull();
    expect(r.queryByTestId('settings-banner')).toBeNull();
    for (const s of SETTINGS_SECTIONS) {
      fireEvent.click(r.getByTestId(`settings-nav-${s.id}`));
      expect(r.getByTestId('settings-section-title').textContent).toBe(t(s.label));
      expect(r.getByRole('main').getAttribute('aria-label')).toBe(t(s.label));
      const head = r.getByTestId('settings-page-head');
      expect(head.querySelector('h1')!.textContent).toBe(t(s.label));
      expect(head.querySelector('p')!.textContent).toBe(t(s.intro));
    }
  });

  it('右侧「配置说明」：非通用分区按 SECTION_HELP 列出卡片说明，通用页没有', async () => {
    const { SECTION_HELP } = await import('../src/components/SettingsView/sectionHelp');
    const r = render(<Harness onClose={() => undefined} start="general" />);
    expect(r.queryByTestId('settings-brand')).toBeNull();
    expect(r.queryByTestId('settings-back')).toBeNull();
    expect(r.queryByTestId('settings-help')).toBeNull();
    fireEvent.click(r.getByTestId('settings-nav-ai'));
    const help = r.getByTestId('settings-help');
    const items = help.querySelectorAll('li');
    expect(items).toHaveLength(SECTION_HELP.ai.length);
    expect(help.textContent).toContain('第三方供应商');
    for (const s of SETTINGS_SECTIONS)
      if (s.id !== 'general' && s.id !== 'about')
        expect(SECTION_HELP[s.id].length).toBeGreaterThan(0);
  });

  it('快捷键：只有应用内快捷键一张表，没有内层标签', () => {
    const r = render(
      <Harness onClose={() => undefined} start="general" deepLink={{ tab: 'shortcuts' }} />,
    );
    expect(r.getByTestId('settings-shortcuts')).toBeTruthy();
    expect(r.queryByTestId('settings-shortcuts-page-tabs')).toBeNull();
    expect(r.queryByTestId('settings-shortcuts-global')).toBeNull();
    expect(r.getByTestId('settings-shortcuts').textContent).not.toContain('截图');
  });

  it('快捷键冲突时顶部出现横幅，列出冲突项；恢复后消失', async () => {
    const { setBinding, resetBindings } = await import('../src/services/shortcuts');
    setBinding('newChat', 'Mod+K'); // 与「命令面板」相同
    const r = render(
      <Harness onClose={() => undefined} start="general" deepLink={{ tab: 'shortcuts' }} />,
    );
    const banner = r.getByTestId('shortcut-conflict-banner');
    expect(banner.textContent).toContain('命令面板');
    expect(banner.textContent).toContain('新对话');
    act(() => resetBindings());
    expect(r.queryByTestId('shortcut-conflict-banner')).toBeNull();
  });

  it('通用：顶部是版本 / 主题 / 语言速览；分组依次为外观、（启动与窗口）、入门引导；版本格跳到关于', () => {
    const r = render(<Harness onClose={() => undefined} start="general" />);
    for (const id of ['version', 'theme', 'language'])
      expect(r.getByTestId(`settings-hero-${id}`)).toBeTruthy();
    expect(r.getByTestId('settings-hero-theme').textContent).toContain('主题');
    const appearance = r.getByTestId('settings-appearance');
    expect(appearance.querySelector('[data-testid="theme-settings"]')).toBeTruthy();
    expect(appearance.querySelector('[data-testid="settings-chat-bg"]')).toBeNull();
    expect(appearance.querySelector('[data-testid="theme-image"]')).toBeTruthy();
    // 没有桌面桥时「启动与窗口」只有语言一行，外加并进来的「新手引导」（左右两张卡：启动与窗口 | 桌面 Nomi）
    const g = r.getByTestId('settings-basic-group');
    expect(g.querySelector('[data-testid="language-settings"]')).toBeTruthy();
    expect(g.querySelector('[data-testid="settings-onboarding"]')).toBeTruthy();
    const order = [...r.container.querySelectorAll('[data-testid]')]
      .map((e) => e.getAttribute('data-testid'))
      .filter((id) =>
        ['settings-appearance', 'settings-basic-group', 'settings-onboarding'].includes(id!),
      );
    expect(order).toEqual(['settings-appearance', 'settings-basic-group', 'settings-onboarding']);
    expect(r.getByTestId('settings-reopen-onboarding')).toBeTruthy();
    expect(r.queryByTestId('settings-updates')).toBeNull();
    fireEvent.click(r.getByTestId('settings-hero-version'));
    expect(r.getByTestId('settings-section-title').textContent).toBe('关于');
    expect(r.getByTestId('settings-about')).toBeTruthy();
  });

  it('「用量与分析」：默认概览，切到「模型质量」懒加载质量面板（自带对比/趋势/请求明细子标签）', async () => {
    installFakeApi({
      'updates.get': () => ({ status: 'idle', currentVersion: '1.1.1', autoCheck: true }),
      'quality.facets': () => ({ models: [], providers: [], keys: [], sources: [], outcomes: [] }),
      'quality.query': () => ({ groups: [], totals: null }),
    });
    const r = render(<Harness onClose={() => undefined} start="ai" />);
    fireEvent.click(r.getByTestId('settings-nav-usage'));
    expect(r.getByTestId('settings-nav-usage').getAttribute('aria-current')).toBe('page');
    expect(r.getByTestId('settings-section-title').textContent).toBe('用量与分析');
    expect(r.getByTestId('settings-usage-page').getAttribute('data-tab')).toBe('overview');
    fireEvent.click(r.getByTestId('settings-usage-page-tab-quality'));
    // 懒加载 chunk 在 Windows CI 上冷启动可能超过默认 1s
    const q = await r.findByTestId('settings-quality', {}, { timeout: 10_000 });
    expect(within(q).getByRole('tablist')).toBeTruthy();
  }, 20_000);

  it('宽分区（模型质量）不显示右侧说明栏，页头「说明」按钮在页头下展开同一组说明', async () => {
    const { SECTION_HELP } = await import('../src/components/SettingsView/sectionHelp');
    const r = render(<Harness onClose={() => undefined} start="usage" />);
    expect(r.queryByTestId('settings-help')).toBeNull();
    expect(r.queryByTestId('settings-help-inline')).toBeNull();
    const toggle = r.getByTestId('settings-help-toggle');
    expect(toggle.getAttribute('aria-expanded')).toBe('false');
    fireEvent.click(toggle);
    expect(toggle.getAttribute('aria-expanded')).toBe('true');
    const help = r.getByTestId('settings-help-inline');
    expect(help.querySelectorAll('li')).toHaveLength(SECTION_HELP.usage.length);
    fireEvent.click(toggle);
    expect(r.queryByTestId('settings-help-inline')).toBeNull();
    // 普通分区没有这个按钮
    fireEvent.click(r.getByTestId('settings-nav-ai'));
    expect(r.queryByTestId('settings-help-toggle')).toBeNull();
    expect(r.getByTestId('settings-help')).toBeTruthy();
  });

  it('菜单有 11 个分区：Nomi 紧跟通用，模型与 Agents合并为 ai，实验性功能在隐私之后，关于在最后', () => {
    const r = render(<Harness onClose={() => undefined} />);
    const ids = r
      .getAllByTestId(/^settings-nav-/)
      .map((e) => e.getAttribute('data-testid')!.replace('settings-nav-', ''));
    expect(ids).toEqual([
      'general',
      'nomi',
      'ai',
      'usage',
      'computer',
      'knowledge',
      'ext',
      'connections',
      'privacy',
      'experimental',
      'about',
    ]);
  });

  it('通用：默认「通用」，还有快捷键 / 语音 / 通知标签（已归档的对话挪到了 Nomi）', () => {
    const r = render(<Harness onClose={() => undefined} start="general" />);
    const page = 'settings-general-page';
    expect(r.getByTestId(page).getAttribute('data-tab')).toBe('basics');
    expect([...tabs(r, page)].map((x) => x.textContent)).toEqual([
      '通用',
      '快捷键',
      '语音',
      '通知 / 灵动岛',
    ]);
    fireEvent.click(r.getByTestId(`${page}-tab-notify`));
    expect(r.getByTestId(page).getAttribute('data-tab')).toBe('notify');
  });

  it('隐私页「导出」按钮切到同页的「数据导出」标签', () => {
    const r = render(<Harness onClose={() => undefined} />);
    fireEvent.click(r.getByTestId('privacy-export'));
    expect(r.getByTestId('settings-privacy-page').getAttribute('data-tab')).toBe('export');
    expect(r.getByTestId('settings-nav-privacy').getAttribute('aria-current')).toBe('page');
  });

  it('知识与记忆没有「笔记」标签；隐私页没有屏幕记忆入口', () => {
    const k = render(<Harness onClose={() => undefined} start="knowledge" />);
    expect(k.queryByTestId('settings-knowledge-tab-notes')).toBeNull();
    cleanup();
    const p = render(<Harness onClose={() => undefined} start="privacy" />);
    expect(p.queryByText('屏幕记忆与排除')).toBeNull();
  });
});

describe('Modal host modes', () => {
  it('inline: no overlay / close button; drawer: shows 在设置中打开', () => {
    const r1 = render(
      <ModalHostContext.Provider value={{ mode: 'inline' }}>
        <Modal open onClose={() => undefined} title="T" data-testid="m">
          body
        </Modal>
      </ModalHostContext.Provider>,
    );
    expect(r1.getByTestId('m').closest('.cd-modal-overlay')).toBeNull();
    expect(r1.queryByLabelText('关闭')).toBeNull();
    cleanup();
    const open = vi.fn();
    const r2 = render(
      <ModalHostContext.Provider value={{ mode: 'drawer', onOpenSettings: open }}>
        <Modal open onClose={() => undefined} title="T" data-testid="m">
          <Modal open onClose={() => undefined} title="child" data-testid="child">
            x
          </Modal>
        </Modal>
      </ModalHostContext.Provider>,
    );
    expect(r2.getByTestId('m').className).toContain('cd-modal--drawer');
    // 子对话框不继承宿主模式
    expect(r2.getByTestId('child').className).not.toContain('cd-modal--drawer');
    fireEvent.click(r2.getAllByTestId('open-in-settings')[0]!);
    expect(open).toHaveBeenCalled();
  });
});
