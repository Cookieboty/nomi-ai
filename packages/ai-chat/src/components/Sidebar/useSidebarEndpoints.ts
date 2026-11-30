import { useEffect, useRef } from 'react';

import type { ConversationBackend } from '../../types/chat';

import type { Meta } from './types';

interface ModeRedirectOptions {
  isDev: boolean;
  list: Meta[];
  current: string | undefined;
  open: (id: string) => Promise<void>;
  createFor: (b: ConversationBackend) => Promise<void>;
}

/**
 * 模式切换：普通模式下当前会话若是 CLI 会话，自动换到最近的 Nomi 会话（没有则新建）；
 * 切回开发模式时回到离开前选中的会话。CLI 标签一直在后台运行。
 */
export function useModeRedirect({ isDev, list, current, open, createFor }: ModeRedirectOptions) {
  const leftDevOn = useRef<string | null>(null);
  const redirecting = useRef(false);
  const currentMeta = list.find((x) => x.id === current);
  useEffect(() => {
    if (isDev) {
      const back = leftDevOn.current;
      leftDevOn.current = null;
      if (back && back !== current && list.some((x) => x.id === back)) void open(back);
      return;
    }
    if (!currentMeta || currentMeta.backend === 'nomi' || redirecting.current || !list.length)
      return;
    redirecting.current = true;
    leftDevOn.current = currentMeta.id;
    const nomi = list.find((x) => x.backend === 'nomi');
    // 一次性的模式切换重定向（受 redirecting 保护），不会级联渲染

    void Promise.resolve(nomi ? open(nomi.id) : createFor('nomi')).finally(() => {
      redirecting.current = false;
    });
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isDev, currentMeta?.id, currentMeta?.backend, list.length]);
}
