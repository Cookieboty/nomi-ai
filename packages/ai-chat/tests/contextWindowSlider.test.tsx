// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import {
  buildSessionContextStops,
  ContextWindowSlider,
} from '../src/components/ModelControls/ContextWindowSlider';

describe('ContextWindowSlider', () => {
  afterEach(cleanup);
  it('builds 64K·128K·standard·512K·1M stops and extends 2M when model max > 1.1M', () => {
    const std200 = buildSessionContextStops(200_000, 1_000_000, true);
    expect(std200.map((s) => s.label)).toEqual(['64K', '128K', '200K', '512K', '1M']);
    expect(std200.find((s) => s.tokens === 200_000)?.isStandard).toBe(true);
    expect(std200.filter((s) => s.disabled)).toHaveLength(0);

    const std256 = buildSessionContextStops(262_144, 1_048_576, true);
    expect(std256.map((s) => s.label)).toEqual(['64K', '128K', '262K', '512K', '1M']);

    const twoM = buildSessionContextStops(200_000, 2_000_000, true);
    expect(twoM.map((s) => s.label)).toEqual(['64K', '128K', '200K', '512K', '1M', '2M']);
    expect(twoM[5]?.tokens).toBe(2_000_000);
  });

  it('marks stops above model physical max as disabled', () => {
    const capped = buildSessionContextStops(131_072, 131_072, false);
    expect(capped.filter((s) => !s.disabled).map((s) => s.label)).toEqual(['64K', '128K']);
    expect(capped.filter((s) => s.disabled).map((s) => s.label)).toEqual(['256K', '512K', '1M']);
  });

  it('triggers amber state beyond standard window and allows keyboard navigation & restore', () => {
    const onChange = vi.fn();
    render(
      <ContextWindowSlider
        mode="session"
        standard={200_000}
        max={1_000_000}
        defaultTokens={200_000}
        value={524_288}
        hasLongTier
        priceNote=">200K +price"
        onChange={onChange}
      />,
    );

    const group = screen.getByTestId('context-window-group');
    expect(group.getAttribute('data-over-standard')).toBe('true');
    expect(group.textContent).toContain('>200K +price');

    const slider = screen.getByTestId('context-window-slider');
    expect(slider.getAttribute('data-state')).toBe('manual');
    fireEvent.keyDown(slider, { key: 'ArrowRight' });
    expect(onChange).toHaveBeenCalledWith(1_000_000);

    fireEvent.click(screen.getByTestId('context-window-restore'));
    expect(onChange).toHaveBeenCalledWith(null);
  });

  it('always renders starfield manual track even when following model default (no Auto state)', () => {
    render(
      <ContextWindowSlider
        mode="session"
        standard={200_000}
        max={1_000_000}
        defaultTokens={200_000}
        value={null}
        onChange={vi.fn()}
      />,
    );
    expect(screen.getByTestId('context-window-slider').getAttribute('data-state')).toBe('manual');
    expect(screen.queryByTestId('slider-auto-crystal')).toBeNull();
    expect(screen.getByTestId('context-window-group').textContent).not.toContain('Auto');
    expect(screen.getByTestId('context-window-value').textContent).toBe('200K');
  });

  it('renders global mode with unlimited max stop = 0', () => {
    const onChange = vi.fn();
    render(<ContextWindowSlider mode="global" value={200_000} onChange={onChange} />);
    const slider = screen.getByTestId('models-context-tier-slider');
    fireEvent.keyDown(slider, { key: 'End' });
    expect(onChange).toHaveBeenCalledWith(0);
  });
});
