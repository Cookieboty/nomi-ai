// @vitest-environment happy-dom
import { act, cleanup, fireEvent, render, waitFor, within } from '@testing-library/react';
import React from 'react';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';

import { ModelControls } from '../src/components/ModelControls';
import {
  clearModelCatalogCache,
  type BackendModelCatalog,
  type HarnessTabMeta,
  type ReasoningEffort,
} from '../src/services/harnessClient';
import { openModelMenu } from '../src/services/modelMenu';
import { resetGatewayStateCache } from '../src/services/nomiModel';

import { installFakeApi, resetFakeApi } from './helpers/fakeApi';

vi.mock('../src/services/api', async () => (await import('./helpers/fakeApi')).fakeApiModule());

/** 形状与主进程从 CLI 读到的目录一致（Codex：config 未指定默认模型时 defaultModel = null） */
const codexLevels: ReasoningEffort[] = ['low', 'medium', 'high', 'xhigh'];
const catalog: BackendModelCatalog = {
  backend: 'codex',
  defaultModel: null,
  models: [
    { id: 'gpt-5.6-sol', label: 'GPT-5.6 Sol', reasoning: true, efforts: codexLevels },
    {
      id: 'gpt-6-pro',
      label: 'GPT-6 Pro',
      reasoning: true,
      efforts: ['low', 'medium', 'high', 'xhigh', 'max', 'ultra'],
      defaultEffort: 'medium',
    },
    { id: 'gpt-4.1', label: 'GPT-4.1', reasoning: false, efforts: [] },
  ],
};

const claudeLevels: ReasoningEffort[] = ['low', 'medium', 'high', 'xhigh', 'max'];
const claudeCatalog: BackendModelCatalog = {
  backend: 'claude',
  defaultModel: { id: 'default', label: 'Opus 5.5', reasoning: true, efforts: claudeLevels },
  models: [
    { id: 'opus', label: 'Opus 5.5', reasoning: true, efforts: claudeLevels },
    {
      id: 'fable',
      label: 'Fable 5.1',
      reasoning: true,
      efforts: claudeLevels,
      defaultEffort: 'high',
    },
    {
      id: 'claude-opus-4-6',
      label: 'Opus 4.6',
      reasoning: true,
      efforts: ['low', 'medium', 'high', 'max'],
    },
    { id: 'claude-haiku-4-5-20251001', label: 'Haiku 4.5', reasoning: false, efforts: [] },
  ],
};

const baseTab: HarnessTabMeta = {
  id: 'cx',
  title: 'X',
  backend: 'codex',
  cwd: '/w',
  cliSessionId: null,
  status: 'idle',
  unread: 0,
  createdAt: 0,
  updatedAt: 0,
  permissionMode: 'default',
  modelOverride: null,
  reasoningEffort: null,
};

function setup(opts: { catalog: BackendModelCatalog | null; tabOver?: Partial<HarnessTabMeta> }) {
  let current = { ...baseTab, ...opts.tabOver };
  const invoke = vi.fn(async (ch: string, i?: Record<string, unknown>) => {
    if (ch === 'harness.modelCatalog') return opts.catalog;
    if (ch === 'harness.tabModel') {
      const model = String(i?.model ?? '');
      current = { ...current, modelOverride: model || null };
      if (!model) current.reasoningEffort = null;
      if (model === 'gpt-4.1') current.reasoningEffort = null;
      return { ...current };
    }
    if (ch === 'harness.tabEffort') {
      const e = i?.effort as ReasoningEffort | null;
      current = { ...current, reasoningEffort: e };
      return { ...current };
    }
    return {};
  });
  installFakeApi(invoke);

  const rerender = render(<ModelControls tab={current} />);
  return {
    invoke,
    current: () => current,
    ...rerender,
    rerenderWith: () => rerender.rerender(<ModelControls tab={current} />),
  };
}

beforeEach(() => {
  document.body.innerHTML = '';
});
afterEach(() => {
  cleanup();
  clearModelCatalogCache();
  resetFakeApi();
  resetGatewayStateCache();
});

describe('ModelControls', () => {
  it('无模型目录的后端不渲染任何按钮', () => {
    const { container } = setup({ catalog: null });
    expect(container.childElementCount).toBe(0);
  });

  it('默认状态只有一个按钮，显示「默认模型」', async () => {
    const { findByTestId, queryByTestId } = setup({ catalog });
    const chip = await findByTestId('model-chip');
    expect(chip.textContent).toContain('默认模型');
    expect(queryByTestId('effort-chip')).toBeNull();
  });

  it('按钮合并显示「模型 · 档位」', async () => {
    const { findByTestId } = setup({
      catalog,
      tabOver: { modelOverride: 'gpt-5.6-sol', reasoningEffort: 'high' },
    });
    expect((await findByTestId('model-chip')).textContent).toContain('GPT-5.6 Sol · 高');
  });

  it('浮层默认页：思考深度滑杆与模型入口', async () => {
    const { findByTestId, getByTestId, queryByTestId } = setup({
      catalog,
      tabOver: { modelOverride: 'gpt-5.6-sol', reasoningEffort: 'high' },
    });
    fireEvent.click(await findByTestId('model-chip'));
    expect(queryByTestId('effort-title')).toBeNull();
    expect(queryByTestId('effort-hint')).toBeNull();
    expect(getByTestId('model-open').textContent).toContain('GPT-5.6 Sol');
    const slider = getByTestId('effort-slider');
    expect(slider.getAttribute('role')).toBe('slider');
    expect(slider.getAttribute('aria-valuetext')).toBe('高');
    expect(slider.getAttribute('aria-valuenow')).toBe('2');
  });

  it('点「模型名 ›」进入模型页，选模型后回到滑杆页（浮层不关）', async () => {
    const { findByTestId, getByTestId, queryByTestId, invoke } = setup({ catalog });
    fireEvent.click(await findByTestId('model-chip'));
    fireEvent.click(getByTestId('model-open'));
    const menu = getByTestId('model-menu');
    // 模型页是共享的 ModelPicker（与 Nomi 对话的模型下拉同一个组件）
    expect(within(menu).getByTestId('model-picker-menu')).toBeTruthy();
    expect(within(menu).getByTestId('model-gpt-5.6-sol').textContent).toContain('GPT-5.6 Sol');
    expect(within(menu).getByTestId('model-gpt-4.1').textContent).toContain('GPT-4.1');
    expect(queryByTestId('effort-slider')).toBeNull();
    fireEvent.click(getByTestId('model-gpt-5.6-sol'));
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabModel', {
        id: 'cx',
        model: 'gpt-5.6-sol',
        expectSource: 'official',
      }),
    );
    expect(getByTestId('effort-slider')).toBeTruthy();
  });

  it('/model 打开同一个浮层：直接到模型列表（不插卡片）', async () => {
    const { findByTestId, queryByTestId } = setup({ catalog });
    await findByTestId('model-chip');
    expect(queryByTestId('model-menu')).toBeNull();
    // 浮层的打开方法在目录到手后的 effect 里登记；负载高时芯片可能先于登记渲染出来
    await waitFor(() => {
      let opened = false;
      act(() => {
        opened = openModelMenu('cx');
      });
      expect(opened).toBe(true);
    });
    expect(await findByTestId('model-menu')).toBeTruthy();
    expect(await findByTestId('model-gpt-6-pro')).toBeTruthy();
    expect(openModelMenu('other-tab')).toBe(false);
  });

  it('只能从目录里选模型：没有「自定义模型 id」入口；当前模型不在目录里时照样显示出来', async () => {
    const { findByTestId, getByTestId, queryByTestId } = setup({
      catalog,
      tabOver: { modelOverride: 'gpt-7-codex' },
    });
    fireEvent.click(await findByTestId('model-chip'));
    fireEvent.click(getByTestId('model-open'));
    expect(queryByTestId('model-custom-toggle')).toBeNull();
    expect(queryByTestId('model-custom-input')).toBeNull();
    expect(getByTestId('model-current-custom').textContent).toContain('gpt-7-codex');
  });

  it('键盘 ← → 调档发起 tab-effort；「恢复默认」发 null', async () => {
    const { findByTestId, getByTestId, invoke } = setup({
      catalog,
      tabOver: { modelOverride: 'gpt-5.6-sol', reasoningEffort: 'medium' },
    });
    fireEvent.click(await findByTestId('model-chip'));
    const slider = getByTestId('effort-slider');
    fireEvent.keyDown(slider, { key: 'ArrowRight' });
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabEffort', { id: 'cx', effort: 'high' }),
    );
    fireEvent.keyDown(slider, { key: 'Home' });
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabEffort', { id: 'cx', effort: 'low' }),
    );
    fireEvent.click(getByTestId('effort-default'));
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabEffort', { id: 'cx', effort: null }),
    );
  });

  it('未设档位：滑杆定位到 CLI 返回的默认档位，仍无「恢复默认」', async () => {
    const { findByTestId, getByTestId, queryByTestId } = setup({
      catalog: claudeCatalog,
      tabOver: { backend: 'claude', modelOverride: 'fable' },
    });
    fireEvent.click(await findByTestId('model-chip'));
    expect(queryByTestId('effort-title')).toBeNull();
    expect(queryByTestId('effort-hint')).toBeNull();
    expect(getByTestId('effort-slider').getAttribute('aria-valuenow')).toBe('2');
    expect(getByTestId('effort-slider').getAttribute('aria-valuetext')).toBe('高');
    expect(queryByTestId('effort-default')).toBeNull();
  });

  it('未设档位：底部模型按钮同时显示 CLI 默认思考档位', async () => {
    const { findByTestId } = setup({
      catalog: claudeCatalog,
      tabOver: { backend: 'claude', modelOverride: 'fable' },
    });
    expect((await findByTestId('model-chip')).textContent).toContain('Fable 5.1 · 高');
  });

  it('未设档位且 CLI 没给默认档位：说明由 CLI 按模型决定，不留一个空滑杆', async () => {
    const { findByTestId, getByTestId, queryByTestId, rerender } = setup({
      catalog: claudeCatalog,
      tabOver: { backend: 'claude' },
    });
    fireEvent.click(await findByTestId('model-chip'));
    expect(getByTestId('effort-default-unknown').textContent).toBe(
      '默认：由 Claude Code 按模型决定',
    );
    expect(getByTestId('effort-slider').getAttribute('aria-valuetext')).toBe('默认');
    expect(queryByTestId('effort-default')).toBeNull();

    // 知道默认档位（Fable 5.1）或已选了档位时不显示这句说明
    rerender(<ModelControls tab={{ ...baseTab, backend: 'claude', modelOverride: 'fable' }} />);
    expect(queryByTestId('effort-default-unknown')).toBeNull();
    rerender(<ModelControls tab={{ ...baseTab, backend: 'claude', reasoningEffort: 'low' }} />);
    expect(queryByTestId('effort-default-unknown')).toBeNull();
    expect(getByTestId('effort-default')).toBeTruthy();
  });

  it('非推理模型（gpt-4.1）直接隐藏思考深度区块与滑杆', async () => {
    const { findByTestId, queryByTestId } = setup({
      catalog,
      tabOver: { modelOverride: 'gpt-4.1' },
    });
    fireEvent.click(await findByTestId('model-chip'));
    expect(queryByTestId('effort-title')).toBeNull();
    expect(queryByTestId('effort-slider')).toBeNull();
    expect(queryByTestId('effort-unavailable')).toBeNull();
    expect(queryByTestId('effort-hint')).toBeNull();
  });

  it('未知自定义模型仍显示滑杆，并在模型页标为当前', async () => {
    const { findByTestId, getByTestId } = setup({ catalog, tabOver: { modelOverride: 'gpt-9-x' } });
    fireEvent.click(await findByTestId('model-chip'));
    expect(getByTestId('effort-slider')).toBeTruthy();
    fireEvent.click(getByTestId('model-open'));
    expect(getByTestId('model-current-custom').getAttribute('aria-selected')).toBe('true');
  });

  it('没选模型且 CLI 没给默认模型：滑杆用目录并集（含 ultra）', async () => {
    const { findByTestId, queryByTestId, getByTestId } = setup({ catalog });
    fireEvent.click(await findByTestId('model-chip'));
    expect(getByTestId('effort-ultra')).toBeTruthy();
    expect(getByTestId('effort-low')).toBeTruthy();
    expect(queryByTestId('effort-minimal')).toBeNull();
  });

  it('Claude：按模型取档位（Opus 4.6 无 xhigh），End 跳到最高', async () => {
    const { findByTestId, getByTestId, queryByTestId, invoke } = setup({
      catalog: claudeCatalog,
      tabOver: { backend: 'claude', modelOverride: 'claude-opus-4-6' },
    });
    fireEvent.click(await findByTestId('model-chip'));
    expect(queryByTestId('effort-minimal')).toBeNull();
    expect(queryByTestId('effort-xhigh')).toBeNull();
    fireEvent.keyDown(getByTestId('effort-slider'), { key: 'End' });
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabEffort', { id: 'cx', effort: 'max' }),
    );
  });

  it('第三方来源的标签：按 source=thirdParty 要网关的模型，直接打开模型列表、没有思考深度和自定义 id', async () => {
    let current: HarnessTabMeta = { ...baseTab, source: 'thirdParty' };
    const gatewayCatalog: BackendModelCatalog = {
      backend: 'codex',
      provider: { id: 'gateway', name: '第三方模型' },
      defaultModel: { id: 'ds/v4', label: 'DeepSeek / v4', reasoning: false, efforts: [] },
      models: [
        { id: 'ds/v4', label: 'DeepSeek / v4', reasoning: false, efforts: [] },
        { id: 'kimi/k3', label: 'Kimi / k3', reasoning: false, efforts: [] },
      ],
    };
    const invoke = vi.fn(async (ch: string, i?: Record<string, unknown>) => {
      if (ch === 'harness.modelCatalog') return gatewayCatalog;
      if (ch === 'harness.tabModel') {
        current = { ...current, modelOverride: String(i?.model ?? '') || null };
        return { ...current };
      }
      return {};
    });
    installFakeApi(invoke);
    const r = render(<ModelControls tab={current} />);
    const chip = await r.findByTestId('model-chip');
    expect(invoke).toHaveBeenCalledWith('harness.modelCatalog', {
      backend: 'codex',
      source: 'thirdParty',
    });
    expect(chip.textContent).toBe('v4');
    fireEvent.click(chip);
    const menu = await r.findByTestId('model-menu');
    // 只有模型页：没有「‹ 模型」返回
    expect(within(menu).queryByTestId('model-back')).toBeNull();
    expect(within(menu).queryByTestId('effort-view')).toBeNull();
    expect(within(menu).queryByTestId('effort-slider')).toBeNull();
    expect(within(menu).queryByText('无思考深度')).toBeNull();
    expect(within(menu).queryByTestId('model-custom-toggle')).toBeNull();
    fireEvent.click(within(menu).getByTestId('model-kimi/k3'));
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabModel', {
        id: 'cx',
        model: 'kimi/k3',
        expectSource: 'thirdParty',
      }),
    );
    await waitFor(() => expect(r.queryByTestId('model-menu')).toBeNull());
    fireEvent.click(r.getByTestId('model-chip'));
    fireEvent.click(within(await r.findByTestId('model-menu')).getByTestId('model-refresh'));
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.modelCatalog', {
        backend: 'codex',
        refresh: true,
        source: 'thirdParty',
      }),
    );
  });

  it('第三方模型（如 MAAS / deepseek）：思考深度与 Nomi 对话同一套——按网关的模型能力出档位，不给选「不思考」，没选过落在第二档', async () => {
    const thinking = {
      control: 'effort',
      levels: ['off', 'low', 'medium', 'high'],
      default: 'low',
    };
    const model = (id: string, th?: object) => ({
      id,
      enabled: true,
      effective: {
        ctx: 262_000,
        maxOutput: 1,
        source: 'catalog',
        maxOutputSource: 'catalog',
        ...(th ? { thinking: th } : {}),
      },
    });
    const gatewayState = {
      status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
      providers: [
        {
          id: 'maas',
          name: 'MAAS',
          enabled: true,
          urls: {},
          keys: [],
          models: [model('deepseek-v4.1-flash', thinking), model('glm-5.3')],
        },
      ],
      clients: { codex: { models: {} } },
      allowedPrivateHosts: [],
      port: 1,
    };
    const ds = 'maas/deepseek-v4.1-flash';
    let current: HarnessTabMeta = { ...baseTab, source: 'thirdParty', modelOverride: ds };
    const invoke = vi.fn(async (ch: string, i?: Record<string, unknown>) => {
      if (ch === 'gateway.state') return gatewayState;
      if (ch === 'harness.modelCatalog')
        return {
          backend: 'codex',
          provider: { id: 'gateway', name: '第三方模型' },
          defaultModel: null,
          models: [
            { id: ds, label: 'MAAS / deepseek-v4.1-flash', reasoning: false, efforts: [] },
            { id: 'maas/glm-5.3', label: 'MAAS / glm-5.3', reasoning: false, efforts: [] },
          ],
        };
      if (ch === 'harness.tabEffort') {
        current = { ...current, reasoningEffort: i?.effort as ReasoningEffort | null };
        return { ...current };
      }
      if (ch === 'harness.tabModel') {
        current = { ...current, modelOverride: String(i?.model ?? '') || null };
        return { ...current };
      }
      return {};
    });
    installFakeApi(invoke);
    const r = render(<ModelControls tab={current} />);
    await waitFor(() => expect(invoke).toHaveBeenCalledWith('gateway.state'));
    await act(async () => {});
    // 按钮和 Nomi 对话一样显示「模型 · 档位」：没选过 = 最高档降一档（medium，off 不算）
    await waitFor(() => expect(r.getByTestId('model-chip').textContent).toContain('中'));
    fireEvent.click(r.getByTestId('model-chip'));
    // 先停在档位页，模型入口在里面
    const slider = await r.findByTestId('effort-slider');
    expect(slider.getAttribute('aria-valuetext')).toBe('中');
    expect(slider.getAttribute('aria-valuenow')).toBe('1');
    expect(r.getByTestId('model-open').textContent).toContain('deepseek-v4.1-flash');
    fireEvent.keyDown(slider, { key: 'End' });
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabEffort', { id: 'cx', effort: 'high' }),
    );
    // 「不思考」不在可选档位里：Home 回到 low，不会发 off
    r.rerender(<ModelControls tab={current} />);
    expect(r.getByTestId('model-chip').textContent).toContain('高');
    fireEvent.keyDown(r.getByTestId('effort-slider'), { key: 'Home' });
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabEffort', { id: 'cx', effort: 'low' }),
    );
    expect(invoke).not.toHaveBeenCalledWith('harness.tabEffort', { id: 'cx', effort: 'off' });
    // 换到网关里没有思考深度的模型：选完收起浮层；再打开直接是模型列表
    fireEvent.click(r.getByTestId('model-open'));
    const menu = await r.findByTestId('model-menu');
    fireEvent.click(within(menu).getByTestId('model-maas/glm-5.3'));
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabModel', {
        id: 'cx',
        model: 'maas/glm-5.3',
        expectSource: 'thirdParty',
      }),
    );
    await waitFor(() => expect(r.queryByTestId('model-menu')).toBeNull());
    r.rerender(<ModelControls tab={current} />);
    expect(r.getByTestId('model-chip').textContent).not.toContain('·');
    fireEvent.click(r.getByTestId('model-chip'));
    await r.findByTestId('model-menu');
    expect(r.queryByTestId('effort-slider')).toBeNull();
  });

  it('第三方同协议原生模型（claude+claude-opus-5-5 / codex+gpt-5）：未手选时留给 CLI 默认，不拼假档位', async () => {
    const claudeThinking = {
      control: 'adaptive',
      levels: ['low', 'medium', 'high', 'xhigh', 'max'],
      default: 'medium',
    };
    const gptThinking = {
      control: 'effort',
      levels: ['minimal', 'low', 'medium', 'high'],
      default: 'low',
    };
    const gw = {
      status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
      providers: [
        {
          id: 'relay',
          name: 'Relay',
          enabled: true,
          urls: {},
          keys: [],
          models: [
            {
              id: 'claude-opus-5-5',
              enabled: true,
              effective: {
                ctx: 262_144,
                maxOutput: 128_000,
                source: 'catalog',
                maxOutputSource: 'catalog',
                thinking: claudeThinking,
              },
            },
            {
              id: 'gpt-5',
              enabled: true,
              effective: {
                ctx: 262_144,
                maxOutput: 128_000,
                source: 'catalog',
                maxOutputSource: 'catalog',
                thinking: gptThinking,
              },
            },
          ],
        },
      ],
      clients: { claude: { models: {} }, codex: { models: {} } },
      allowedPrivateHosts: [],
      port: 1,
    };

    for (const tc of [
      { backend: 'claude' as const, ref: 'relay/claude-opus-5-5', label: 'Claude Code' },
      { backend: 'codex' as const, ref: 'relay/gpt-5', label: 'Codex' },
    ]) {
      let current: HarnessTabMeta = {
        ...baseTab,
        backend: tc.backend,
        source: 'thirdParty',
        modelOverride: tc.ref,
      };
      const invoke = vi.fn(async (ch: string, i?: Record<string, unknown>) => {
        if (ch === 'gateway.state') return gw;
        if (ch === 'harness.modelCatalog')
          return {
            backend: tc.backend,
            provider: { id: 'gateway', name: '第三方模型' },
            defaultModel: null,
            models: [
              {
                id: tc.ref,
                label: `Relay / ${tc.ref.split('/')[1]}`,
                reasoning: false,
                efforts: [],
              },
            ],
          };
        if (ch === 'harness.tabEffort') {
          current = { ...current, reasoningEffort: i?.effort as ReasoningEffort | null };
          return { ...current };
        }
        return {};
      });
      installFakeApi(invoke);
      const r = render(<ModelControls tab={current} />);
      await waitFor(() => expect(invoke).toHaveBeenCalledWith('gateway.state'));
      await act(async () => {});
      expect(r.getByTestId('model-chip').textContent).not.toContain('·');

      fireEvent.click(r.getByTestId('model-chip'));
      const slider = await r.findByTestId('effort-slider');
      expect(slider.getAttribute('aria-valuenow')).toBeNull();
      expect(r.getByTestId('effort-default-unknown').textContent).toContain(tc.label);

      fireEvent.keyDown(slider, { key: 'End' });
      const wantMax = tc.backend === 'claude' ? 'max' : 'high';
      await waitFor(() =>
        expect(invoke).toHaveBeenCalledWith('harness.tabEffort', { id: 'cx', effort: wantMax }),
      );
      r.rerender(<ModelControls tab={current} />);
      expect(r.getByTestId('model-chip').textContent).toContain('·');

      fireEvent.click(r.getByTestId('effort-default'));
      await waitFor(() =>
        expect(invoke).toHaveBeenCalledWith('harness.tabEffort', { id: 'cx', effort: null }),
      );
      r.rerender(<ModelControls tab={current} />);
      expect(r.getByTestId('model-chip').textContent).not.toContain('·');
      cleanup();
      resetFakeApi();
    }
  });

  it('长上下文：分档计价的第三方模型在模型页有「标准 / 长上下文」一组，价格写清楚', async () => {
    const ref = 'amux/openai/gpt-6.1-sol';
    const gatewayState = {
      status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
      providers: [
        {
          id: 'amux',
          name: 'Amux',
          enabled: true,
          urls: {},
          keys: [],
          models: [
            {
              id: 'openai/gpt-6.1-sol',
              enabled: true,
              effective: {
                ctx: 272_000,
                maxOutput: 128_000,
                source: 'catalog',
                maxOutputSource: 'catalog',
                longContext: {
                  standard: 272_000,
                  full: 922_000,
                  on: false,
                  price: { size: 272_000, input: 2, output: 10, tierInput: 4, tierOutput: 15 },
                },
              },
            },
          ],
        },
      ],
      clients: { codex: { models: {} } },
      allowedPrivateHosts: [],
      port: 1,
    };
    let current: HarnessTabMeta = { ...baseTab, source: 'thirdParty', modelOverride: ref };
    const invoke = vi.fn(async (ch: string, i?: Record<string, unknown>) => {
      if (ch === 'gateway.state') return gatewayState;
      if (ch === 'harness.modelCatalog')
        return {
          backend: 'codex',
          provider: { id: 'amux', name: 'Amux' },
          defaultModel: null,
          models: [{ id: ref, label: 'GPT-6.1 Sol', reasoning: true, efforts: [] }],
        };
      if (ch === 'harness.tabLongContext') {
        const on = i?.on as boolean | null;
        current = { ...current, longContext: on === null ? null : { model: ref, on } };
        return { ...current };
      }
      return {};
    });
    installFakeApi(invoke);
    const r = render(<ModelControls tab={current} />);
    // 应用里网关状态早已缓存；测试里先等它到达再开菜单
    await waitFor(() => expect(invoke).toHaveBeenCalledWith('gateway.state'));
    await act(async () => {});
    fireEvent.click(await r.findByTestId('model-chip'));
    const group = await r.findByTestId('long-context-group');
    // 抹零显示：922,000 → 922K，标准档 → 标准 272K
    expect(group.textContent).toContain('标准 272K');
    expect(group.textContent).toContain('922K');
    expect(r.getByTestId('long-context-value').textContent).toBe('272K');
    expect(group.textContent).toContain('超过 272K 的请求按输入 $4/M（标准 $2/M）计费');
    fireEvent.keyDown(r.getByTestId('long-context-slider'), { key: 'End' });
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabLongContext', {
        id: 'cx',
        on: true,
        tokens: 922_000,
      }),
    );
    // 开启后按钮带「长」标记；点「恢复默认」与模型默认相同 → 存 null
    r.rerender(<ModelControls tab={current} />);
    expect((await r.findByTestId('model-chip-long')).textContent).toBe('长');
    fireEvent.click(await r.findByTestId('long-context-restore'));
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabLongContext', {
        id: 'cx',
        on: null,
        tokens: null,
      }),
    );
  });

  it('同时支持思考深度与长上下文的第三方 CLI 模型在首屏档位页直接提供长上下文开关', async () => {
    const ref = 'maas/deepseek-v4.1-flash';
    const gatewayState = {
      status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
      providers: [
        {
          id: 'maas',
          name: 'MAAS',
          enabled: true,
          urls: {},
          keys: [],
          models: [
            {
              id: 'deepseek-v4.1-flash',
              enabled: true,
              effective: {
                ctx: 262_144,
                maxOutput: 128_000,
                source: 'catalog',
                maxOutputSource: 'catalog',
                thinking: { control: 'effort', levels: ['low', 'high', 'max'], default: 'high' },
                longContext: {
                  standard: 262_144,
                  full: 1_048_576,
                  on: false,
                },
              },
            },
          ],
        },
      ],
      clients: { codex: { models: {} } },
      allowedPrivateHosts: [],
      port: 1,
    };
    let current: HarnessTabMeta = { ...baseTab, source: 'thirdParty', modelOverride: ref };
    const invoke = vi.fn(async (ch: string, i?: Record<string, unknown>) => {
      if (ch === 'gateway.state') return gatewayState;
      if (ch === 'harness.modelCatalog')
        return {
          backend: 'codex',
          provider: { id: 'maas', name: 'MAAS' },
          defaultModel: null,
          models: [{ id: ref, label: 'deepseek-v4.1-flash', reasoning: true, efforts: [] }],
        };
      if (ch === 'harness.tabLongContext') {
        const on = i?.on as boolean | null;
        current = { ...current, longContext: on === null ? null : { model: ref, on } };
        return { ...current };
      }
      return {};
    });
    installFakeApi(invoke);
    const r = render(<ModelControls tab={current} />);
    await waitFor(() => expect(invoke).toHaveBeenCalledWith('gateway.state'));
    await act(async () => {});
    fireEvent.click(await r.findByTestId('model-chip'));

    const row = await r.findByTestId('model-long-context');
    expect(row.textContent).toContain('标准 262K');
    expect(row.textContent).toContain('1M');
    expect(r.getByTestId('model-long-context-value').textContent).toBe('262K');

    fireEvent.keyDown(r.getByTestId('model-long-context-slider'), { key: 'End' });
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabLongContext', {
        id: 'cx',
        on: true,
        tokens: 1_048_576,
      }),
    );
    r.rerender(<ModelControls tab={current} />);
    expect((await r.findByTestId('model-chip-long')).textContent).toBe('长');
    expect(r.getByTestId('model-long-context-value').textContent).toBe('1M');

    fireEvent.click(r.getByTestId('model-long-context-restore'));
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabLongContext', {
        id: 'cx',
        on: null,
        tokens: null,
      }),
    );
  });

  it('模型多于 8 个时模型页有搜索：按 id / 名称过滤，回车选第一个，Esc 先清空搜索词', async () => {
    const models = Array.from({ length: 12 }, (_, i) => ({
      id: `anthropic/claude-${i}`,
      label: i === 7 ? 'Claude Opus' : undefined,
      reasoning: false,
      efforts: [],
    }));
    models.push({ id: 'openai/gpt-6', label: undefined, reasoning: false, efforts: [] });
    const catalog: BackendModelCatalog = {
      backend: 'codex',
      provider: { id: 'amux', name: 'Amux' },
      defaultModel: null,
      models,
    };
    const invoke = vi.fn(async (ch: string) => (ch === 'harness.modelCatalog' ? catalog : {}));
    installFakeApi(invoke);
    const r = render(<ModelControls tab={{ ...baseTab, source: 'thirdParty' }} />);
    fireEvent.click(await r.findByTestId('model-chip'));
    const menu = await r.findByTestId('model-menu');
    const search = within(menu).getByTestId('model-picker-search');
    fireEvent.change(search, { target: { value: 'opus' } });
    expect(within(menu).getByTestId('model-anthropic/claude-7')).toBeTruthy();
    expect(within(menu).queryByTestId('model-openai/gpt-6')).toBeNull();
    expect(within(menu).queryByTestId('model-default')).toBeNull();
    fireEvent.change(search, { target: { value: 'nothing-here' } });
    expect(within(menu).getByText('无匹配项')).toBeTruthy();
    fireEvent.keyDown(search, { key: 'Escape' });
    expect((search as HTMLInputElement).value).toBe('');
    expect(r.queryByTestId('model-menu')).not.toBeNull();
    fireEvent.change(search, { target: { value: 'GPT' } });
    fireEvent.keyDown(search, { key: 'Enter' });
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.tabModel', {
        id: 'cx',
        model: 'openai/gpt-6',
        expectSource: 'thirdParty',
      }),
    );
  });

  it('模型不多时也有搜索框（与 Nomi 对话的模型下拉一致）', async () => {
    const catalog: BackendModelCatalog = {
      backend: 'codex',
      provider: { id: 'amux', name: 'Amux' },
      defaultModel: null,
      models: [{ id: 'a/b', reasoning: false, efforts: [] }],
    };
    const invoke = vi.fn(async (ch: string) => (ch === 'harness.modelCatalog' ? catalog : {}));
    installFakeApi(invoke);
    const r = render(<ModelControls tab={{ ...baseTab, source: 'thirdParty' }} />);
    fireEvent.click(await r.findByTestId('model-chip'));
    await r.findByTestId('model-menu');
    expect(r.getByTestId('model-picker-search')).toBeTruthy();
  });

  it('来源从官方切到第三方：重新按第三方要目录；官方仍不带 source', async () => {
    const invoke = vi.fn(async (ch: string) => {
      if (ch === 'harness.modelCatalog') return catalog;
      return {};
    });
    installFakeApi(invoke);
    const r = render(<ModelControls tab={baseTab} />);
    await r.findByTestId('model-chip');
    expect(invoke).toHaveBeenCalledWith('harness.modelCatalog', { backend: 'codex' });
    r.rerender(<ModelControls tab={{ ...baseTab, source: 'thirdParty' }} />);
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.modelCatalog', {
        backend: 'codex',
        source: 'thirdParty',
      }),
    );
  });

  it('Claude：按钮显示 CLI 给的默认模型名；不支持思考深度的模型不显示滑杆', async () => {
    const { findByTestId, getByTestId } = setup({
      catalog: claudeCatalog,
      tabOver: { backend: 'claude' },
    });
    // 按钮直接显示 CLI 默认用的模型名，浮层只显示当前模型值
    expect((await findByTestId('model-chip')).textContent).toContain('Opus 5.5');
    expect((await findByTestId('model-chip')).textContent).not.toContain('默认');
    fireEvent.click(getByTestId('model-chip'));
    expect(getByTestId('model-open').textContent).toContain('Opus 5.5');
    expect(getByTestId('model-open').textContent).not.toContain('默认');
    expect(getByTestId('effort-max')).toBeTruthy();
    cleanup();
    const r = setup({
      catalog: claudeCatalog,
      tabOver: { backend: 'claude', modelOverride: 'claude-haiku-4-5-20251001' },
    });
    fireEvent.click(await r.findByTestId('model-chip'));
    expect(r.queryByTestId('effort-title')).toBeNull();
    expect(r.queryByTestId('effort-slider')).toBeNull();
    expect(r.queryByTestId('effort-unavailable')).toBeNull();
    expect(r.queryByTestId('effort-hint')).toBeNull();
  });

  it('读不到目录：只有默认，显示原因；刷新按钮让主进程重读', async () => {
    const { findByTestId, getByTestId, queryByTestId, invoke } = setup({
      catalog: { backend: 'grok', models: [], defaultModel: null, error: 'not authenticated' },
      tabOver: { backend: 'grok' },
    });
    fireEvent.click(await findByTestId('model-chip'));
    expect(queryByTestId('effort-slider')).toBeNull();
    expect(queryByTestId('effort-title')).toBeNull();
    expect(queryByTestId('effort-unavailable')).toBeNull();
    expect(queryByTestId('effort-hint')).toBeNull();
    fireEvent.click(getByTestId('model-open'));
    expect(getByTestId('model-error').textContent).toContain('not authenticated');
    expect(getByTestId('model-default')).toBeTruthy();
    expect(queryByTestId('model-custom-toggle')).toBeNull();
    fireEvent.click(getByTestId('model-refresh'));
    await waitFor(() =>
      expect(invoke).toHaveBeenCalledWith('harness.modelCatalog', {
        backend: 'grok',
        refresh: true,
      }),
    );
  });

  it('CLI 读目录较慢时先显示不可点的占位按钮，读完换成真正的按钮', async () => {
    let resolve: (c: BackendModelCatalog) => void = () => undefined;
    const pending = new Promise<BackendModelCatalog>((r) => (resolve = r));
    const invoke = vi.fn(async (ch: string) => {
      if (ch === 'harness.modelCatalog') return pending;
      return {};
    });
    installFakeApi(invoke);
    const r = render(<ModelControls tab={{ ...baseTab, backend: 'claude' }} />);
    const loading = await r.findByTestId('model-chip-loading');
    expect((loading as HTMLButtonElement).disabled).toBe(true);
    resolve(claudeCatalog);
    expect((await r.findByTestId('model-chip')).textContent).toContain('Opus 5.5');
    expect(r.queryByTestId('model-chip-loading')).toBeNull();
  });
  it('Gemini：无文档化思考深度控制，直接隐藏思考深度区块且不在模型页显示占位提示', async () => {
    const geminiCatalog: BackendModelCatalog = {
      backend: 'gemini',
      defaultModel: {
        id: 'gemini-2.5-pro',
        label: 'Gemini 2.5 Pro',
        reasoning: true,
        efforts: ['low', 'high'],
      },
      models: [
        {
          id: 'gemini-2.5-pro',
          label: 'Gemini 2.5 Pro',
          reasoning: true,
          efforts: ['low', 'high'],
        },
      ],
    };
    const { findByTestId, getByTestId, queryByTestId } = setup({
      catalog: geminiCatalog,
      tabOver: { backend: 'gemini', modelOverride: 'gemini-2.5-pro' },
    });
    fireEvent.click(await findByTestId('model-chip'));
    expect(queryByTestId('effort-slider')).toBeNull();
    expect(queryByTestId('effort-unavailable')).toBeNull();
    expect(queryByTestId('effort-hint')).toBeNull();
    fireEvent.click(getByTestId('model-open'));
    expect(queryByTestId('effort-hint')).toBeNull();
  });

  it('dsh：无文档化思考深度控制，直接隐藏思考深度区块', async () => {
    const dshCatalog: BackendModelCatalog = {
      backend: 'dsh',
      defaultModel: {
        id: 'deepseek-v4',
        label: 'DeepSeek V4',
        reasoning: true,
        efforts: ['medium'],
      },
      models: [{ id: 'deepseek-v4', label: 'DeepSeek V4', reasoning: true, efforts: ['medium'] }],
    };
    const { findByTestId, queryByTestId } = setup({
      catalog: dshCatalog,
      tabOver: { backend: 'dsh', modelOverride: 'deepseek-v4' },
    });
    fireEvent.click(await findByTestId('model-chip'));
    expect(queryByTestId('effort-slider')).toBeNull();
    expect(queryByTestId('effort-unavailable')).toBeNull();
    expect(queryByTestId('effort-hint')).toBeNull();
  });
});

// 放在文件最后：网关状态是模块级共享缓存，前面不依赖网关状态的用例不受这里设的默认供应商影响
describe('ModelControls（会话的供应商分组）', () => {
  describe('聊过的第三方会话：原来的供应商与默认供应商', () => {
    const prov = (id: string, name: string, models: string[]) => ({
      id,
      name,
      enabled: true,
      urls: {},
      keys: [],
      models: models.map((m) => ({ id: m, enabled: true, toolCalling: true })),
    });
    const gatewayState = {
      status: { state: 'running', port: 1, url: 'http://127.0.0.1:1' },
      providers: [prov('old', 'OldCo', ['glm-a', 'glm-b']), prov('neu', 'NewCo', ['ds-x'])],
      clients: { codex: { models: { main: 'neu/ds-x' } } },
      allowedPrivateHosts: [],
      port: 1,
    };
    const gwCatalog: BackendModelCatalog = {
      backend: 'codex',
      provider: { id: 'gateway', name: '第三方模型' },
      defaultModel: { id: 'neu/ds-x', label: 'NewCo / ds-x', reasoning: false, efforts: [] },
      models: [
        { id: 'old/glm-a', label: 'OldCo / glm-a', reasoning: false, efforts: [] },
        { id: 'old/glm-b', label: 'OldCo / glm-b', reasoning: false, efforts: [] },
        { id: 'neu/ds-x', label: 'NewCo / ds-x', reasoning: false, efforts: [] },
      ],
    };
    const open = async (
      tab: HarnessTabMeta,
      gw: object = gatewayState,
      cat: BackendModelCatalog = gwCatalog,
    ) => {
      const invoke = vi.fn(async (ch: string, i?: Record<string, unknown>) => {
        if (ch === 'gateway.state') return gw;
        if (ch === 'harness.modelCatalog') return cat;
        if (ch === 'harness.tabModel') return { ...tab, modelOverride: String(i?.model) };
        if (ch === 'cliAccount.list')
          return [
            {
              id: 'acct-1',
              kind: 'codex',
              label: 'Default Official',
              loggedIn: true,
              identity: null,
              active: true,
              inUse: 0,
              createdAt: 0,
            },
          ];
        return {};
      });
      installFakeApi(invoke);
      const r = render(<ModelControls tab={tab} />);
      await waitFor(() => expect(invoke).toHaveBeenCalledWith('gateway.state'));
      await act(async () => {});
      return { r, invoke };
    };

    it('两家不同：按供应商分标签（停在会话原来的供应商），勾在会话上次用的模型上，没有「默认模型」一行', async () => {
      const tab = { ...baseTab, source: 'thirdParty' as const, lastServedRef: 'old/glm-b' };
      const { r, invoke } = await open(tab);
      const chip = await r.findByTestId('model-chip');
      expect(chip.textContent).toBe('glm-b');
      fireEvent.click(chip);
      const menu = await r.findByTestId('model-menu');
      const tabs = within(menu).getAllByRole('tab');
      expect(tabs.map((x) => x.textContent)).toEqual(['OldCo', 'NewCo']);
      // 组的说明放在标签的悬停提示里
      expect(tabs[0]!.querySelector('span')?.getAttribute('title')).toBe(
        '本会话原来的供应商 · OldCo',
      );
      expect(tabs[1]!.querySelector('span')?.getAttribute('title')).toBe('默认供应商 · NewCo');
      expect(tabs[0]!.getAttribute('aria-selected')).toBe('true');
      expect(within(menu).getByTestId('model-old/glm-a')).toBeTruthy();
      expect(within(menu).getByTestId('model-old/glm-b').getAttribute('aria-selected')).toBe(
        'true',
      );
      expect(within(menu).queryByTestId('model-neu/ds-x')).toBeNull();
      expect(within(menu).queryByTestId('model-default')).toBeNull();
      // 换到别的供应商的模型：原地切换
      fireEvent.click(tabs[1]!);
      expect(within(menu).queryByTestId('model-old/glm-a')).toBeNull();
      fireEvent.click(within(menu).getByTestId('model-neu/ds-x'));
      await waitFor(() =>
        expect(invoke).toHaveBeenCalledWith('harness.tabModel', {
          id: 'cx',
          model: 'neu/ds-x',
          expectSource: 'thirdParty',
        }),
      );
    });

    it('第三方模型页右侧按厂商筛选；没聊过的会话也能切到别的供应商', async () => {
      const gw = {
        ...gatewayState,
        providers: [
          ...gatewayState.providers,
          prov('mix', 'MixCo', ['claude-x', 'gpt-y', 'mystery']),
        ],
      };
      const cat: BackendModelCatalog = {
        ...gwCatalog,
        models: [
          ...gwCatalog.models,
          { id: 'mix/claude-x', label: 'MixCo / claude-x', reasoning: false, efforts: [] },
          { id: 'mix/gpt-y', label: 'MixCo / gpt-y', reasoning: false, efforts: [] },
          { id: 'mix/mystery', label: 'MixCo / mystery', reasoning: false, efforts: [] },
        ],
      };
      const { r } = await open({ ...baseTab, source: 'thirdParty' }, gw, cat);
      fireEvent.click(await r.findByTestId('model-chip'));
      const menu = await r.findByTestId('model-menu');
      expect(within(menu).getAllByRole('tab')).toHaveLength(3);
      fireEvent.click(within(menu).getByRole('tab', { name: 'MixCo' }));
      fireEvent.click(within(menu).getByTestId('model-picker-vendor-anthropic'));
      expect(within(menu).getByTestId('model-mix/claude-x')).toBeTruthy();
      expect(within(menu).queryByTestId('model-mix/gpt-y')).toBeNull();
      fireEvent.click(within(menu).getByTestId('model-picker-vendor-'));
      expect(within(menu).getByTestId('model-mix/mystery')).toBeTruthy();
      expect(within(menu).queryByTestId('model-mix/claude-x')).toBeNull();
    });

    it('第三方模型页：去掉厂商前缀、按厂商分组、右侧显示上下文，刷新挪到供应商标签行', async () => {
      const mix = prov('mix', 'MixCo', ['anthropic/claude-x', 'openai/gpt-y']);
      mix.models[0] = { ...mix.models[0]!, ctx: 200_000 } as (typeof mix.models)[number];
      const gw = { ...gatewayState, providers: [...gatewayState.providers, mix] };
      const cat: BackendModelCatalog = {
        ...gwCatalog,
        models: [
          ...gwCatalog.models,
          {
            id: 'mix/anthropic/claude-x',
            label: 'MixCo / anthropic/claude-x',
            reasoning: false,
            efforts: [],
          },
          { id: 'mix/openai/gpt-y', label: 'MixCo / openai/gpt-y', reasoning: false, efforts: [] },
          {
            id: 'mix/openai/gpt-image-2',
            label: 'MixCo / openai/gpt-image-2',
            reasoning: false,
            efforts: [],
          },
        ],
      };
      const { r } = await open({ ...baseTab, source: 'thirdParty' }, gw, cat);
      fireEvent.click(await r.findByTestId('model-chip'));
      const menu = await r.findByTestId('model-menu');
      // 刷新在供应商标签行的右端
      expect(
        within(menu).getByTestId('model-refresh').closest('.cd-model-picker__header'),
      ).toBeTruthy();
      fireEvent.click(within(menu).getByRole('tab', { name: 'MixCo' }));
      const row = within(menu).getByTestId('model-mix/anthropic/claude-x');
      expect(row.textContent).toContain('claude-x');
      expect(row.textContent).not.toContain('anthropic/');
      expect(row.textContent).toContain('200K');
      expect(row.getAttribute('data-value')).toBe('mix/anthropic/claude-x');
      // 生图模型不能给 agent 用，不列
      expect(within(menu).queryByTestId('model-mix/openai/gpt-image-2')).toBeNull();
      // 厂商分组标题按左侧图标栏的顺序
      const groups = () =>
        [...menu.querySelectorAll('.cd-dropdown__group')].map((g) => g.textContent);
      // 最后一组是「切换到官方账号」
      expect(groups()).toEqual(['OpenAI', 'Anthropic', '默认 · 官方账号']);
      // 选了厂商就不再按厂商分组
      fireEvent.click(within(menu).getByTestId('model-picker-vendor-openai'));
      expect(groups()).toEqual(['默认 · 官方账号']);
    });

    it('换到默认供应商并聊过一轮后停在它的标签；没聊过的会话停在默认供应商的标签', async () => {
      const { r } = await open({
        ...baseTab,
        source: 'thirdParty',
        lastServedRef: 'neu/ds-x',
      });
      fireEvent.click(await r.findByTestId('model-chip'));
      const menu = await r.findByTestId('model-menu');
      expect(within(menu).queryByTestId('model-group-neu')).toBeNull();
      expect(within(menu).queryByTestId('model-old/glm-a')).toBeNull();
      expect(within(menu).getByTestId('model-neu/ds-x').getAttribute('aria-selected')).toBe('true');
      cleanup();
      const fresh = await open({ ...baseTab, source: 'thirdParty' });
      fireEvent.click(await fresh.r.findByTestId('model-chip'));
      const m2 = await fresh.r.findByTestId('model-menu');
      expect(within(m2).getByTestId('model-default')).toBeTruthy();
      expect(within(m2).queryByTestId('model-old/glm-a')).toBeNull();
    });
    it('默认是官方账号：第三方会话的模型列表最后有「切换到官方账号」，选中即切换来源', async () => {
      const { r, invoke } = await open({
        ...baseTab,
        source: 'thirdParty',
        lastServedRef: 'old/glm-b',
      });
      fireEvent.click(await r.findByTestId('model-chip'));
      const menu = await r.findByTestId('model-menu');
      expect([...menu.querySelectorAll('.cd-dropdown__group')].map((g) => g.textContent)).toContain(
        '默认 · 官方账号',
      );
      fireEvent.click(within(menu).getByTestId('model-switch-official'));
      await waitFor(() =>
        expect(invoke).toHaveBeenCalledWith('harness.tabSource', { id: 'cx', source: 'official' }),
      );
    });

    it('官方标签的模型页与 Nomi 的选择器同形：CLI 自己的模型 + 每个供应商一个标签，选中即切到第三方', async () => {
      const gw = {
        ...gatewayState,
        clients: { codex: { newTabSource: 'thirdParty', models: { main: 'neu/ds-x' } } },
      };
      const { r, invoke } = await open({ ...baseTab, source: 'official' }, gw, catalog);
      fireEvent.click(await r.findByTestId('model-chip'));
      fireEvent.click(await r.findByTestId('model-open'));
      const menu = await r.findByTestId('model-menu');
      // 第一个标签是 CLI 自己的模型；网关供应商各一个标签，默认供应商标在提示上
      expect(within(menu).getByTestId('model-picker-tab-__cli')).toBeTruthy();
      expect(within(menu).getByTestId('model-picker-tab-old')).toBeTruthy();
      const neu = within(menu).getByTestId('model-picker-tab-neu');
      expect(neu.getAttribute('title') ?? neu.textContent).toContain('NewCo');
      // 不再另列平铺的「默认供应商」一组
      expect(within(menu).queryByTestId('model-group-switch')).toBeNull();
      fireEvent.click(neu);
      fireEvent.click(within(menu).getByTestId('model-neu/ds-x'));
      await waitFor(() =>
        expect(invoke).toHaveBeenCalledWith('harness.tabSource', {
          id: 'cx',
          source: 'thirdParty',
          model: 'neu/ds-x',
        }),
      );
    });
  });

  it('刷新遇非登录临时错误时保留模型列表与当前选中项并显示警告，登录失效时不复用，下次成功刷新恢复', async () => {
    let mode: 'ok' | 'transient' | 'auth' | 'recovered' = 'ok';
    const recoveredCatalog: BackendModelCatalog = {
      ...catalog,
      models: [
        ...catalog.models,
        { id: 'gpt-6-mini', label: 'GPT-6 Mini', reasoning: true, efforts: codexLevels },
      ],
    };
    const invoke = vi.fn(async (ch: string) => {
      if (ch === 'harness.modelCatalog') {
        if (mode === 'ok') return catalog;
        if (mode === 'transient') {
          return { ...catalog, refreshError: 'temporary network timeout' };
        }
        if (mode === 'recovered') return recoveredCatalog;
        return { backend: 'codex', models: [], defaultModel: null, error: 'not authenticated' };
      }
      return {};
    });
    installFakeApi(invoke);
    const tab: HarnessTabMeta = {
      ...baseTab,
      modelOverride: 'gpt-5.6-sol',
      reasoningEffort: 'high',
    };
    const r = render(<ModelControls tab={tab} />);

    fireEvent.click(await r.findByTestId('model-chip'));
    fireEvent.click(r.getByTestId('model-open'));
    expect(r.getByTestId('model-gpt-5.6-sol').getAttribute('aria-selected')).toBe('true');
    expect(r.getByTestId('model-gpt-6-pro')).toBeTruthy();

    // 1. 临时错误：保留已有列表与当前选中项，并显示警告
    mode = 'transient';
    fireEvent.click(r.getByTestId('model-refresh'));
    await waitFor(() =>
      expect(r.getByTestId('model-error').textContent).toContain('temporary network timeout'),
    );
    expect(r.getByTestId('model-gpt-5.6-sol').getAttribute('aria-selected')).toBe('true');
    expect(r.getByTestId('model-gpt-6-pro')).toBeTruthy();

    // 2. 下一次成功刷新：清除警告并展示更新后的模型列表
    mode = 'recovered';
    fireEvent.click(r.getByTestId('model-refresh'));
    await waitFor(() => expect(r.queryByTestId('model-error')).toBeNull());
    expect(r.getByTestId('model-gpt-6-mini')).toBeTruthy();

    // 3. 登录失效：不复用旧缓存，列表清空且重新渲染不读回旧内存缓存
    mode = 'auth';
    fireEvent.click(r.getByTestId('model-refresh'));
    await waitFor(() =>
      expect(r.getByTestId('model-error').textContent).toContain('not authenticated'),
    );
    expect(r.queryByTestId('model-gpt-6-pro')).toBeNull();

    cleanup();
    const callCountBeforeReopen = invoke.mock.calls.filter(
      ([ch]) => ch === 'harness.modelCatalog',
    ).length;
    const reopened = render(<ModelControls tab={tab} />);
    fireEvent.click(await reopened.findByTestId('model-chip'));
    fireEvent.click(reopened.getByTestId('model-open'));
    await waitFor(() =>
      expect(
        invoke.mock.calls.filter(([ch]) => ch === 'harness.modelCatalog').length,
      ).toBeGreaterThan(callCountBeforeReopen),
    );
    expect(reopened.getByTestId('model-error').textContent).toContain('not authenticated');
    expect(reopened.queryByTestId('model-gpt-6-pro')).toBeNull();
  });
});
