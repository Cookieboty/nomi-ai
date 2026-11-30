// @vitest-environment happy-dom
import { describe, expect, it, beforeEach } from 'vitest';

import {
  dropRetiredPrefs,
  getChatMode,
  setChatMode,
  getSmartTitle,
  setSmartTitle,
  subscribeSmartTitle,
} from '../src/services/chatPrefs';

describe('chatPrefs', () => {
  beforeEach(() => {
    localStorage.clear();
  });

  it('defaults to normal mode', () => {
    expect(getChatMode()).toBe('normal');
  });

  it('persists the mode', () => {
    setChatMode('dev');
    expect(getChatMode()).toBe('dev');
  });

  it('drops the retired sidebar endpoint prefs (the project tree is global now)', () => {
    localStorage.setItem('ai-chat:conversationListView', 'by-endpoint');
    localStorage.setItem('ai-chat:endpointFilter', 'codex');
    localStorage.setItem('ai-chat:sidebarEndpoints', '{"codex":"show"}');
    localStorage.setItem('ai-chat:sidebarEndpointOrder', '["codex"]');
    dropRetiredPrefs();
    expect(localStorage.getItem('ai-chat:conversationListView')).toBeNull();
    expect(localStorage.getItem('ai-chat:endpointFilter')).toBeNull();
    expect(localStorage.getItem('ai-chat:sidebarEndpoints')).toBeNull();
    expect(localStorage.getItem('ai-chat:sidebarEndpointOrder')).toBeNull();
  });
});

describe('smart chat titles', () => {
  beforeEach(() => localStorage.clear());

  it('defaults to on; turning it off persists and notifies', () => {
    expect(getSmartTitle()).toBe(true);
    let n = 0;
    const off = subscribeSmartTitle(() => n++);
    setSmartTitle(false);
    expect(getSmartTitle()).toBe(false);
    expect(localStorage.getItem('ai-chat:smartTitle')).toBe('off');
    setSmartTitle(true);
    expect(getSmartTitle()).toBe(true);
    expect(n).toBe(2);
    off();
  });
});
