import { describe, expect, it } from 'vitest';

import {
  extractPlanFromTodoTool,
  normalizePlanEntries,
  normalizePlanPriority,
  normalizePlanStatus,
} from '../src/utils/planExtract';

describe('planExtract', () => {
  it('normalizes status aliases and falls back to pending', () => {
    expect(normalizePlanStatus('in_progress')).toBe('in_progress');
    expect(normalizePlanStatus(' Running ')).toBe('in_progress');
    expect(normalizePlanStatus('DONE')).toBe('completed');
    expect(normalizePlanStatus('error')).toBe('failed');
    expect(normalizePlanStatus('canceled')).toBe('skipped');
    expect(normalizePlanStatus('whatever')).toBe('pending');
    expect(normalizePlanStatus(3)).toBe('pending');
    expect(normalizePlanStatus(undefined)).toBe('pending');
  });

  it('keeps only known priorities', () => {
    expect(normalizePlanPriority('HIGH')).toBe('high');
    expect(normalizePlanPriority('low')).toBe('low');
    expect(normalizePlanPriority('urgent')).toBeUndefined();
    expect(normalizePlanPriority(1)).toBeUndefined();
  });

  it('normalizes entries from any of the supported text fields and skips empty ones', () => {
    expect(
      normalizePlanEntries([
        { content: ' Read code ', status: 'completed', priority: 'high' },
        { title: 'Write tests', status: 'active' },
        { step: 'Ship' },
        { text: '   ' },
        null,
        'plain string',
        { subject: 'Review', priority: 'nope' },
      ]),
    ).toEqual([
      { content: 'Read code', status: 'completed', priority: 'high' },
      { content: 'Write tests', status: 'in_progress' },
      { content: 'Ship', status: 'pending' },
      { content: 'Review', status: 'pending' },
    ]);
    expect(normalizePlanEntries(undefined)).toEqual([]);
    expect(normalizePlanEntries({})).toEqual([]);
    expect(normalizePlanEntries([])).toEqual([]);
  });

  it('extracts a plan from todo / update_steps / update_plan tool inputs', () => {
    for (const key of ['steps', 'plan', 'todos', 'entries']) {
      expect(
        extractPlanFromTodoTool({ input: JSON.stringify({ [key]: [{ content: 'A' }] }) }),
      ).toEqual([{ content: 'A', status: 'pending' }]);
    }
  });

  it('returns null for missing, malformed, non-object or empty inputs', () => {
    expect(extractPlanFromTodoTool({})).toBeNull();
    expect(extractPlanFromTodoTool({ input: '{not json' })).toBeNull();
    expect(extractPlanFromTodoTool({ input: '[1,2]' })).toBeNull();
    expect(extractPlanFromTodoTool({ input: '{"other":[]}' })).toBeNull();
    expect(extractPlanFromTodoTool({ input: '{"todos":[{"content":"  "}]}' })).toBeNull();
  });
});
