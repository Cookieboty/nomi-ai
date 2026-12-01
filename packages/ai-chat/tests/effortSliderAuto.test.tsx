// @vitest-environment jsdom
import { readFileSync } from 'node:fs';

import { repoPath } from '@nomi-ai/repo-paths';
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { isAutoOrchestratorModel } from '../src/components/ModelControls/effortLabel';
import { EffortSlider } from '../src/components/ModelControls/EffortSlider';
import {
  ModelEffortChip,
  type ModelEffortSource,
} from '../src/components/ModelControls/ModelEffortChip';

function makeSource(overrides: Partial<ModelEffortSource['effort']>): ModelEffortSource {
  return {
    label: 'Gemini 4 Carbon · 高',
    brand: 'gemini',
    ariaLabel: 'Gemini 4 Carbon · 高',
    menuLabel: '模型与思考深度',
    initialView: 'effort',
    menuCommandView: 'model',
    menuKey: '',
    modelLabel: 'Gemini 4 Carbon',
    modelRowAria: '切换模型',
    effort: {
      supported: true,
      levels: ['low', 'medium', 'high', 'xhigh'],
      value: 'high',
      explicit: false,
      defaultUnknownNote: null,
      onCommit: vi.fn(),
      onRestore: vi.fn(),
      ...overrides,
    },
    model: {
      providers: [],
      value: null,
      showBack: true,
      wide: false,
      onPick: () => 'effort',
    },
  };
}

describe('EffortSlider Auto trigger & composer/chatview flow border', () => {
  afterEach(cleanup);

  it('renders starfield manual track when model has a known default effort (explicit: false)', () => {
    render(<ModelEffortChip prefix="m" effortPrefix="e" source={makeSource({})} />);
    fireEvent.click(screen.getByTestId('m-chip'));

    const slider = screen.getByTestId('effort-slider');
    expect(slider.getAttribute('data-state')).toBe('manual');
    expect(screen.getByTestId('effort-slider-fill')).toBeTruthy();
    expect(screen.getByTestId('effort-slider-thumb')).toBeTruthy();
    expect(screen.queryByTestId('slider-auto-crystal')).toBeNull();
    expect(screen.getByTestId('e-view').textContent).not.toContain('Auto');
  });

  it('renders cut-crystal Auto bar only when default effort is unknown (value: null) or lockedAuto', () => {
    const onCommit = vi.fn();
    const { rerender } = render(
      <ModelEffortChip
        prefix="m"
        effortPrefix="e"
        source={makeSource({
          value: null,
          defaultUnknownNote: '由 Antigravity 按模型决定',
          onCommit,
        })}
      />,
    );
    fireEvent.click(screen.getByTestId('m-chip'));

    const autoSlider = screen.getByTestId('effort-slider');
    expect(autoSlider.getAttribute('data-state')).toBe('auto');
    expect(screen.getByTestId('slider-auto-crystal')).toBeTruthy();
    expect(screen.getByTestId('e-view').textContent).toContain('Auto');

    fireEvent.keyDown(autoSlider, { key: 'ArrowRight' });
    expect(onCommit).toHaveBeenCalledWith('low');

    const lockedCommit = vi.fn();
    rerender(
      <EffortSlider
        levels={[]}
        value={null}
        lockedAuto
        onPreview={vi.fn()}
        onCommit={lockedCommit}
      />,
    );
    const locked = screen.getByTestId('effort-slider');
    expect(locked.getAttribute('data-state')).toBe('auto');
    expect(locked.getAttribute('aria-disabled')).toBe('true');
    expect(screen.getByTestId('slider-auto-crystal')).toBeTruthy();
    fireEvent.keyDown(locked, { key: 'ArrowRight' });
    expect(lockedCommit).not.toHaveBeenCalled();
  });

  it('identifies orchestrator / auto models accurately without matching normal models', () => {
    expect(isAutoOrchestratorModel('gemini-pro-orchestrator')).toBe(true);
    expect(isAutoOrchestratorModel('gemini-pro-orchestrator-neon')).toBe(true);
    expect(isAutoOrchestratorModel('auto')).toBe(true);
    expect(isAutoOrchestratorModel('gemini-4-carbon')).toBe(false);
    expect(isAutoOrchestratorModel('gpt-4.1')).toBe(false);
  });

  it('keeps prism flow border on composer inputWrapper only and removes it from workspace-card', () => {
    const inputCss = readFileSync(
      repoPath('packages/ai-chat/src/components/MessageInput/index.module.css'),
      'utf8',
    );
    const appCss = readFileSync(repoPath('packages/ai-chat/src/App.css'), 'utf8');

    expect(inputCss).toContain('cdComposerPrismFlow');
    expect(inputCss).not.toMatch(/\.inputWrapper::before\s*\{\s*display:\s*none;\s*\}/);
    expect(appCss).not.toContain('.workspace-card::after');
    expect(appCss).not.toContain('cdWorkspacePrismFlow');
  });
});
