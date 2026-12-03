/** 助手正文的 Markdown 渲染：react-markdown + remark-gfm + rehype-highlight；
 *  components 覆盖以维持代码块复制按钮、链接协议白名单、图片放大能力。 */
import { Icon, t, useLocale } from '@nomi-ai/ui';
import { IconCheck as Check, IconCopy as Copy } from '@tabler/icons-react';
import React, {
  createContext,
  lazy,
  Suspense,
  useContext,
  memo,
  useEffect,
  useMemo,
  useState,
  useSyncExternalStore,
} from 'react';
import ReactMarkdown, { type Components } from 'react-markdown';
import remarkGfm from 'remark-gfm';

import { useThrottledText } from '../../hooks/useThrottledText';
import { hasLangFence, hasOpenFence, splitMarkdownChunks } from '../../utils/markdown';
import { streamRenderIntervalMs } from '../../utils/streamPolicy';

import { CiteRef, remarkCiteRefs } from './citeRefs';
import { ConversationInlineCode } from './ConversationInlineCode';
import { ConversationLink } from './ConversationLink';
import { remarkDelegateReport } from './delegateReport';
import { resourceUrlTransform } from './Markdown.helpers';
import styles from './Markdown.module.css';
import {
  isHighlighterReady,
  loadHighlighter,
  rehypeHighlightShared,
  subscribeHighlighter,
} from './markdownHighlight';
import { MarkdownImage } from './MarkdownImage';
import { remarkSafeBreaks } from './remarkSafeBreaks';
import { remarkStandardLinks } from './remarkStandardLinks';

const LazyMermaid = lazy(() =>
  import('./MermaidDiagram').then((m) => ({ default: m.MermaidDiagram })),
);
const DiagramAllowed = createContext(true);

const CodeBlock: React.FC<{ lang: string; code: string; highlightedHtml?: string }> = ({
  lang,
  code,
  highlightedHtml,
}) => {
  const [copied, setCopied] = useState(false);
  const diagramAllowed = useContext(DiagramAllowed);
  const copy = () => {
    void navigator.clipboard
      ?.writeText(code)
      .then(() => {
        setCopied(true);
        window.setTimeout(() => setCopied(false), 1500);
      })
      .catch(() => undefined);
  };
  if (lang.toLowerCase() === 'mermaid' && diagramAllowed) {
    return (
      <Suspense
        fallback={
          <pre className={styles.codePre}>
            <code>{code}</code>
          </pre>
        }
      >
        <LazyMermaid code={code} />
      </Suspense>
    );
  }
  return (
    <div className={styles.codeBlock} data-testid="md-code">
      <div className={styles.codeHead} data-preview-find-ignore>
        <span>{lang || t('ui.usage-tools.code')}</span>
        <button
          type="button"
          className={styles.copyBtn}
          onClick={copy}
          aria-label={t('ui.usage-tools.copy-code')}
        >
          <Icon icon={copied ? Check : Copy} size={13} />
        </button>
      </div>
      <pre className={styles.codePre}>
        {highlightedHtml ? (
          <code
            className={`hljs language-${lang || 'plaintext'}`}
            dangerouslySetInnerHTML={{ __html: highlightedHtml }}
          />
        ) : (
          <code>{code}</code>
        )}
      </pre>
    </div>
  );
};

/** 从 rehype-highlight 已高亮好的 <code> 子树取出纯文本（供复制按钮使用）。*/
function toText(node: React.ReactNode): string {
  if (node == null || typeof node === 'boolean') return '';
  if (typeof node === 'string' || typeof node === 'number') return String(node);
  if (Array.isArray(node)) return node.map(toText).join('');
  if (React.isValidElement<{ children?: React.ReactNode }>(node)) {
    return toText(node.props.children);
  }
  return '';
}

/** rehype-highlight 把语言写在 <code class="language-xxx hljs"> 上，提取之。*/
function langFromClassName(className?: string): string {
  if (!className) return '';
  const m = /\blanguage-([\w+#.-]+)/i.exec(className);
  return m?.[1] ?? '';
}

export const markdownComponents: Components = {
  // 代码：行内直出；代码块（有 language-* class 或多行）走 CodeBlock
  code(props) {
    const { className, children, node, ...rest } = props as React.HTMLAttributes<HTMLElement> & {
      className?: string;
      node?: unknown;
    };
    void node;
    const lang = langFromClassName(className);
    const text = toText(children);
    const isBlock = Boolean(lang) || text.includes('\n');
    if (!isBlock) {
      return (
        <ConversationInlineCode text={text} className={className} {...rest}>
          {children}
        </ConversationInlineCode>
      );
    }
    return (
      <code className={className} {...rest}>
        {children}
      </code>
    );
  },
  // 把 <pre><code> 整体替换为我们的带复制按钮的 CodeBlock
  pre(props) {
    const { children } = props;
    const child = React.Children.toArray(children)[0];
    if (React.isValidElement<{ className?: string; children?: React.ReactNode }>(child)) {
      const lang = langFromClassName(child.props.className);
      const text = toText(child.props.children);
      // 若 rehype-highlight 已把文本解析为 <span class="hljs-..."> 子节点，这里把它们序列化成 HTML
      // 再交给 CodeBlock 内的 <code dangerouslySetInnerHTML>，避免丢失高亮颜色。
      const html = serializeHljsChildren(child.props.children);
      return <CodeBlock lang={lang} code={text} highlightedHtml={html} />;
    }
    return <pre className={styles.codePre}>{children}</pre>;
  },
  a(props) {
    const { node, ...rest } = props;
    void node;
    return <ConversationLink {...rest} />;
  },
  img(props) {
    const { src, alt } = props as { src?: string; alt?: string };
    return <MarkdownImage src={src ?? ''} alt={alt} />;
  },
  table(props) {
    return (
      <div className={styles.tableWrap}>
        <table>{props.children}</table>
      </div>
    );
  },
  // Conversation-only heading density; file-preview headings are maintained separately.
  h1: (p) => <h2>{p.children}</h2>,
  h2: (p) => <h3>{p.children}</h3>,
  h3: (p) => <h4>{p.children}</h4>,
  h4: (p) => <h5>{p.children}</h5>,
  h5: (p) => <h6>{p.children}</h6>,
  h6: (p) => <h6>{p.children}</h6>,
  // 知识库引用 [n]（remarkCiteRefs 产出 <sup data-cite="n">）；其它 sup（脚注等）照常
  sup(props) {
    const { children, node, ...rest } = props as React.HTMLAttributes<HTMLElement> & {
      node?: unknown;
      'data-cite'?: string;
    };
    void node;
    const n = Number(rest['data-cite']);
    if (rest['data-cite'] !== undefined && Number.isInteger(n)) return <CiteRef n={n} />;
    return <sup {...rest}>{children}</sup>;
  },
  li(props) {
    const { className, children, ...rest } = props as React.LiHTMLAttributes<HTMLLIElement> & {
      className?: string;
    };
    // remark-gfm 的任务列表 li 带 className="task-list-item"
    const task = className?.includes('task-list-item');
    return (
      <li className={task ? styles.task : undefined} {...rest}>
        {children}
      </li>
    );
  },
};

/** 把 rehype-highlight 产出的高亮子树序列化为 HTML 字符串，供 CodeBlock 的 <code> 使用。
 *  只允许 <span class="hljs-*"> 这一种结构（rehype-highlight 的输出模式），其它元素忽略成文本，
 *  值一律做 HTML 转义，杜绝注入。*/
function serializeHljsChildren(nodes: React.ReactNode): string {
  const escape = (s: string): string =>
    s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;');
  const walk = (n: React.ReactNode): string => {
    if (n == null || typeof n === 'boolean') return '';
    if (typeof n === 'string' || typeof n === 'number') return escape(String(n));
    if (Array.isArray(n)) return n.map(walk).join('');
    if (React.isValidElement<{ className?: string; children?: React.ReactNode }>(n)) {
      const type = n.type;
      const cls = typeof n.props.className === 'string' ? n.props.className : '';
      if (typeof type === 'string' && type === 'span' && /\bhljs-[\w-]+\b/.test(cls)) {
        return `<span class="${escape(cls)}">${walk(n.props.children)}</span>`;
      }
      return walk(n.props.children);
    }
    return '';
  };
  return walk(nodes);
}

/** 一段（块边界之间）的渲染：文本不变就不重新解析 / 渲染；流式输出时只有最后一段在变 */
const REMARK_PLUGINS = [remarkGfm, remarkSafeBreaks, remarkDelegateReport, remarkStandardLinks];
const REMARK_PLUGINS_CITE = [
  remarkGfm,
  remarkSafeBreaks,
  remarkDelegateReport,
  remarkStandardLinks,
  remarkCiteRefs,
];
const REHYPE_HIGHLIGHT = [rehypeHighlightShared];
const REHYPE_NONE: never[] = [];

function renderChunk(text: string, highlight: boolean, cite = false): React.ReactElement {
  // ReactMarkdown 是不含 hook 的同步函数组件：直接调用拿到元素树，便于按文本缓存
  return ReactMarkdown({
    remarkPlugins: cite ? REMARK_PLUGINS_CITE : REMARK_PLUGINS,
    rehypePlugins: highlight ? REHYPE_HIGHLIGHT : REHYPE_NONE,
    urlTransform: resourceUrlTransform,
    components: markdownComponents,
    skipHtml: true,
    children: text,
  });
}

/**
 * 已定稿文本块的解析结果缓存（按文本 + 是否高亮，LRU，限总字符数与条数）：切回看过的会话时不再重新解析 / 高亮。
 * 流式中的最后一块每个 token 文本都不同，不进缓存（否则会把有用的条目挤掉）。
 * 存的是 React 元素树（比原文大得多），所以预算按原文算得保守一些。
 */
const CACHE_CHAR_BUDGET = 300_000;
const CACHE_MAX_ENTRIES = 400;
const chunkCache = new Map<string, React.ReactElement>();

/**
 * react-markdown 给每个自定义组件元素都带上 hast 节点（props.node，含整棵子树与位置信息），
 * 而这里的组件都不读它：放进缓存前把这些节点清空，缓存只留元素树本身。
 */
function releaseHastNodes(node: React.ReactNode): void {
  if (Array.isArray(node)) {
    for (const n of node) releaseHastNodes(n);
    return;
  }
  if (!React.isValidElement<{ node?: unknown; children?: React.ReactNode }>(node)) return;
  const hast = node.props.node as
    { children?: unknown[]; position?: unknown; data?: unknown } | undefined;
  if (hast && typeof hast === 'object') {
    if (Array.isArray(hast.children)) hast.children = [];
    delete hast.position;
    delete hast.data;
  }
  releaseHastNodes(node.props.children);
}
let cacheChars = 0;

export function renderChunkCached(
  text: string,
  highlight = true,
  cite = false,
): React.ReactElement {
  // 引用按钮通过 context 取来源 / 点击回调，元素树本身只依赖文本：可以按文本缓存
  const key = `${highlight ? 1 : 0}${cite ? 'c' : ''}${text}`;
  const hit = chunkCache.get(key);
  if (hit) {
    chunkCache.delete(key);
    chunkCache.set(key, hit);
    return hit;
  }
  const el = renderChunk(text, highlight, cite);
  if (text.length <= CACHE_CHAR_BUDGET / 4) {
    releaseHastNodes(el);
    chunkCache.set(key, el);
    cacheChars += key.length;
    for (const [k] of chunkCache) {
      if (cacheChars <= CACHE_CHAR_BUDGET && chunkCache.size <= CACHE_MAX_ENTRIES) break;
      chunkCache.delete(k);
      cacheChars -= k.length;
    }
  }
  return el;
}

/** 测试用：清空缓存 */
export function resetChunkCache(): void {
  chunkCache.clear();
  cacheChars = 0;
}

const MarkdownChunk = memo(function MarkdownChunk({
  text,
  settled,
  highlight,
  cite,
}: {
  text: string;
  settled: boolean;
  highlight: boolean;
  cite: boolean;
}) {
  // 语言切换时重渲染：memo 挡住了根组件的更新，这里自己订阅（#140）
  useLocale();
  return settled ? renderChunkCached(text, highlight, cite) : renderChunk(text, highlight, cite);
});

/** 语法高亮器是否已加载（加载好后订阅者重渲染，带语言的代码块这时才上色） */
function useHighlighterReady(): boolean {
  return useSyncExternalStore(subscribeHighlighter, isHighlighterReady, () => false);
}

export const Markdown: React.FC<{
  text: string;
  className?: string;
  /** 正文已定稿（非流式）：解析结果可按文本缓存 */
  settled?: boolean;
  /**
   * 正文正在流式输出：渲染按长度 / 核数分档限频；停在未闭合代码围栏里的最后一块不高亮；
   * 前面已成型的块仍走缓存。回合结束（streaming 变 false）时立即用最终文本渲染并高亮一次。
   */
  streaming?: boolean;
  /** 知识库回答：正文里的 [n] 渲染成引用按钮（需外层 CiteProvider 提供来源） */
  citations?: boolean;
}> = memo(({ text: source, className, settled = false, streaming = false, citations = false }) => {
  // 语言切换时重渲染：memo 挡住了根组件的更新，这里自己订阅（#140）
  useLocale();
  const text = useThrottledText(
    source,
    streaming ? streamRenderIntervalMs(source.length) : 0,
    streaming,
  );
  const ready = useHighlighterReady();
  const wantsHighlight = useMemo(() => hasLangFence(text), [text]);
  useEffect(() => {
    if (wantsHighlight && !ready) void loadHighlighter();
  }, [wantsHighlight, ready]);
  const chunks = useMemo(
    () => (/^ {0,3}\[(?:\\.|[^\]\n])+\]:[ \t]*\S/m.test(text) ? [text] : splitMarkdownChunks(text)),
    [text],
  );
  const lastOpen = streaming && hasOpenFence(chunks[chunks.length - 1] ?? '');
  return (
    <div
      className={`${styles.md} ${className ?? ''}`}
      data-testid="markdown"
      data-streaming={streaming ? 'true' : undefined}
    >
      {chunks.map((c, i) => {
        const last = i === chunks.length - 1;
        return (
          <DiagramAllowed.Provider key={i} value={!(last && lastOpen)}>
            <MarkdownChunk
              key={i}
              text={c}
              settled={settled || !last}
              highlight={ready && !(last && lastOpen)}
              cite={citations}
            />
          </DiagramAllowed.Provider>
        );
      })}
    </div>
  );
});
Markdown.displayName = 'Markdown';
