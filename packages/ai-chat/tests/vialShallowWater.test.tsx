// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook, screen } from '@testing-library/react';
import React from 'react';
import { afterEach, describe, expect, it, vi } from 'vitest';

import { Markdown } from '../src/components/Conversation/Markdown';
import { ContextUsageBar } from '../src/components/SessionWorkspace/ContextUsageBar';
import {
  buildBackWavePath,
  buildCausticPath,
  buildMeniscusCrestPath,
  buildWaveFillPath,
  createShallowWaterSim,
  VIAL_BUBBLE_COUNT,
  VIAL_NODE_COUNT,
} from '../src/components/SessionWorkspace/vialPhysics';
import { useSemanticAura } from '../src/hooks/useSemanticAura';

describe('shallow-water vial physics, optical effects, semantic aura & streaming fade', () => {
  afterEach(() => {
    cleanup();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  it('simulates 24-node shallow-water propagation, wall reflection, damping and bubble lifecycle', () => {
    const sim = createShallowWaterSim(120, { x: 9.5, width: 31, topY: 9.5, bottomY: 165.5 });
    expect(sim.heights.length).toBe(VIAL_NODE_COUNT);
    expect(sim.energy()).toBeCloseTo(0, 4);

    // Inject splash impulse at left side and step forward
    sim.splash(0.15, 30, 2.4);
    expect(sim.velocities[3]).toBeGreaterThan(10);
    const e0 = sim.energy();

    for (let i = 0; i < 8; i++) sim.step(0.016, 1);
    const midEnergy = sim.energy();
    expect(sim.heights[3]).not.toBe(0);
    // Neighbor & boundary wave propagation
    expect(Math.abs(sim.heights[0]!)).toBeGreaterThan(0);

    for (let i = 0; i < 160; i++) sim.step(0.025, 1);
    const settledEnergy = sim.energy();
    expect(settledEnergy).toBeLessThan(midEnergy);
    expect(settledEnergy).toBeLessThan(e0 * 0.1);

    // Changing level triggers sloshing impulse
    sim.setTargetBaseY(80);
    expect(sim.energy()).toBeGreaterThan(1);

    // Pour impulse injects asymmetric surface waves
    sim.pourImpulse(1);
    const ys = sim.getSurfaceYs(1);
    expect(ys).toHaveLength(VIAL_NODE_COUNT);

    // Bubbles rise and recycle smoothly under surface
    const initialBubbles = sim.getBubbles(1);
    expect(initialBubbles).toHaveLength(VIAL_BUBBLE_COUNT);
    for (let i = 0; i < 60; i++) sim.step(0.03, 1);
    const movedBubbles = sim.getBubbles(1);
    expect(movedBubbles.some((b, idx) => b.cy !== initialBubbles[idx]!.cy)).toBe(true);
  });

  it('builds valid curved SVG paths for front/back waves, meniscus crest and caustics', () => {
    const surfaceYs = Array.from(
      { length: VIAL_NODE_COUNT },
      (_, i) => 110 + Math.sin(i * 0.4) * 1.8,
    );
    const front = buildWaveFillPath(surfaceYs, 9.5, 31, 165.5);
    const back = buildBackWavePath(surfaceYs, 9.5, 31, 165.5, -1.6);
    const crest = buildMeniscusCrestPath(surfaceYs, 9.5, 31);
    const caustic = buildCausticPath(surfaceYs, 9.5, 31, 165.5, 4.5, 0.5);

    expect(front).toMatch(/^M [\d.]+ [\d.]+ .* Z$/);
    expect(front).toContain('Q ');
    expect(back).toMatch(/^M [\d.]+ [\d.]+ .* Z$/);
    expect(crest).toMatch(/^M [\d.]+ [\d.]+ Q /);
    expect(caustic).toMatch(/^M [\d.]+ [\d.]+ .* Z$/);
  });

  it('renders animated wave elements in mini & popover vials, handles pointer ripples and cancels rAF on unmount', async () => {
    let nextId = 1;
    const cancelSpy = vi.fn();
    vi.spyOn(window, 'requestAnimationFrame').mockImplementation(() => nextId++);
    vi.spyOn(window, 'cancelAnimationFrame').mockImplementation(cancelSpy);

    const msgs = [
      { id: 'u1', role: 'user' as const, text: 'hello world', at: 1 },
      {
        id: 'a1',
        role: 'assistant' as const,
        text: 'done',
        at: 2,
        usage: { contextTokens: 12_000, contextWindow: 200_000 },
      },
    ];
    const { unmount } = render(<ContextUsageBar messages={msgs} />);
    expect(screen.getByTestId('mini-vial-wave')).toBeTruthy();

    fireEvent.click(screen.getByTestId('context-usage-toggle'));
    const detail = await screen.findByTestId('context-usage-detail');
    expect(screen.getByTestId('vial-wave-back')).toBeTruthy();
    expect(screen.getByTestId('vial-wave-crest')).toBeTruthy();
    expect(screen.getByTestId('vial-caustic')).toBeTruthy();

    // Pointer interaction triggers rim variables & shallow-water splash cleanly without throwing
    const surface = screen.getByTestId('vial-interactive-surface');
    fireEvent.pointerMove(surface, { clientX: 24, clientY: 80 });
    fireEvent.pointerMove(surface, { clientX: 34, clientY: 82 });
    fireEvent.pointerDown(surface, { clientX: 28, clientY: 90 });
    fireEvent.pointerMove(detail, { clientX: 120, clientY: 60 });
    fireEvent.pointerLeave(detail);

    unmount();
    expect(cancelSpy).toHaveBeenCalled();
  });

  it('transitions semantic aura through idle -> active -> settle -> idle (0fps) cleanly', () => {
    vi.useFakeTimers();
    const { result, rerender } = renderHook(
      ({ active }: { active: boolean }) => useSemanticAura(active, 1200),
      { initialProps: { active: false } },
    );
    expect(result.current).toBe('idle');

    rerender({ active: true });
    expect(result.current).toBe('active');

    rerender({ active: false });
    expect(result.current).toBe('settle');

    act(() => {
      vi.advanceTimersByTime(600);
    });
    expect(result.current).toBe('settle');

    // Reactivate mid-settle cancels sleep transition
    rerender({ active: true });
    expect(result.current).toBe('active');

    rerender({ active: false });
    expect(result.current).toBe('settle');
    act(() => {
      vi.advanceTimersByTime(1250);
    });
    expect(result.current).toBe('idle');
  });

  it('marks Markdown container with data-streaming while streaming and clears when settled', () => {
    const { rerender } = render(<Markdown text="Hello prism" streaming />);
    expect(screen.getByTestId('markdown').getAttribute('data-streaming')).toBe('true');

    rerender(<Markdown text="Hello prism" streaming={false} settled />);
    expect(screen.getByTestId('markdown').getAttribute('data-streaming')).toBeNull();
  });
});
