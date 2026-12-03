import { useMemo, type Dispatch, type SetStateAction } from 'react';

import { basename, resourceTarget, workspaceFileHref } from '../../utils/resourceLinks';
import { quoteExcerpt, quoteKey, readQuoteBlock } from '../../utils/selectionQuote';

export interface ComposerReference {
  /** 实例唯一键（由流解析器分配，用于删除与渲染 key） */
  id?: string;
  href: string;
  label: string;
  markdown: string;
  /** 选中文字的引用（「添加到对话」）：胶囊悬停显示全文；没有 = 文件链接 */
  quote?: { text: string; source: string };
}

export interface ParsedComposerReference extends ComposerReference {
  id: string;
}

export interface ComposerDraftStream {
  /** 长度恒为 references.length + 1：segments[i] 为第 i 条引用之前的文本，segments[references.length] 为主输入框文本 */
  segments: string[];
  references: ParsedComposerReference[];
}

export interface DraftInsertCursor {
  segmentIndex: number;
  start: number;
  end?: number;
}

export interface DraftInsertFocus {
  segmentIndex: number;
  caret: number;
}

function assignReferenceIds(references: readonly ComposerReference[]): ParsedComposerReference[] {
  const counts = new Map<string, number>();
  return references.map((ref) => {
    const count = (counts.get(ref.href) ?? 0) + 1;
    counts.set(ref.href, count);
    return {
      ...ref,
      id: count === 1 ? ref.href : `${ref.href}#${count}`,
    };
  });
}

function joinNonEmpty(a: string, b: string): string {
  const leftHas = a.trim().length > 0;
  const rightHas = b.trim().length > 0;
  if (leftHas && rightHas) {
    return `${a.replace(/\n+$/, '')}\n\n${b.replace(/^\n+/, '')}`;
  }
  if (leftHas) return a;
  if (rightHas) return b;
  return a || b;
}

function parseFileReferenceLine(line: string): ComposerReference | null {
  const match = /^[ \t]*\[((?:\\.|[^\]\\])*)\]\(([^\n)]+)\)[ \t]*\r?$/.exec(line);
  const target = match ? resourceTarget(match[2]!) : null;
  if (!target?.path || !target.line || !/^(?:\/|[A-Za-z]:[\\/])/.test(target.path)) {
    return null;
  }
  const label = `${basename(target.path)}:${target.line}-${target.lineEnd ?? target.line}`;
  const safeLabel = label.replace(/[\\[\]]/g, '\\$&');
  const absolute = `${workspaceFileHref('', target.path).replace(/\(/g, '%28').replace(/\)/g, '%29')}:${target.line}-${target.lineEnd ?? target.line}`;
  return { href: absolute, label, markdown: `[${safeLabel}](${absolute})` };
}

function flushSegmentLines(lines: string[]): string {
  if (lines.every((l) => l === '')) return '';
  if (lines[lines.length - 1] === '') lines.pop();
  return lines.join('\n');
}

/**
 * 将草稿 Markdown 解析为严格交替的有序块流：
 * segments[0], references[0], segments[1], ..., references[n-1], segments[n]。
 */
export function parseReferenceDraft(value: string): ComposerDraftStream {
  const references: ComposerReference[] = [];
  const segments: string[] = [];
  const lines = value.split('\n');
  let currentLines: string[] = [];
  let fence: { char: string; length: number } | null = null;

  for (let index = 0; index < lines.length; index++) {
    const line = lines[index]!;
    const marker = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(line);
    if (marker) {
      if (!fence) fence = { char: marker[1]![0]!, length: marker[1]!.length };
      else if (
        marker[1]![0] === fence.char &&
        marker[1]!.length >= fence.length &&
        !marker[2]!.trim()
      ) {
        fence = null;
      }
      currentLines.push(line);
      continue;
    }

    const quoted = !fence ? readQuoteBlock(lines, index) : null;
    if (quoted) {
      segments.push(flushSegmentLines(currentLines));
      currentLines = [];
      references.push({
        href: quoteKey(quoted.markdown),
        label: quoteExcerpt(quoted.quote.text),
        markdown: quoted.markdown,
        quote: quoted.quote,
      });
      index = quoted.end - 1;
      if (lines[index + 1] === '') index++;
      continue;
    }

    const fileRef = !fence ? parseFileReferenceLine(line) : null;
    if (fileRef) {
      segments.push(flushSegmentLines(currentLines));
      currentLines = [];
      references.push(fileRef);
      if (lines[index + 1] === '') index++;
      continue;
    }

    currentLines.push(line);
  }

  if (references.length === 0) {
    return { segments: [value], references: [] };
  }

  const tail = currentLines.every((l) => l === '') ? '' : currentLines.join('\n');
  segments.push(tail);
  return {
    segments,
    references: assignReferenceIds(references),
  };
}

/** 按文档流顺序将 segments 与 references 序列化回 Markdown */
export function serializeReferenceDraft(stream: {
  segments: readonly string[];
  references: readonly ComposerReference[];
}): string {
  const { segments, references } = stream;
  if (!references.length) return segments[0] ?? '';

  type Piece = { kind: 'text'; text: string } | { kind: 'ref'; ref: ComposerReference };
  const pieces: Piece[] = [];

  for (let i = 0; i < references.length; i++) {
    const seg = segments[i] ?? '';
    if (seg !== '') pieces.push({ kind: 'text', text: seg });
    pieces.push({ kind: 'ref', ref: references[i]! });
  }
  const tail = segments[references.length] ?? '';
  if (tail !== '') pieces.push({ kind: 'text', text: tail });

  let out = '';
  for (let i = 0; i < pieces.length; i++) {
    const piece = pieces[i]!;
    const chunk = piece.kind === 'ref' ? piece.ref.markdown : piece.text;
    if (i === 0) {
      out = chunk;
      continue;
    }
    const prev = pieces[i - 1]!;
    const bothFileLinks =
      prev.kind === 'ref' && !prev.ref.quote && piece.kind === 'ref' && !piece.ref.quote;
    out += `${bothFileLinks ? '\n' : '\n\n'}${chunk}`;
  }
  return out;
}

function deduplicateExtraStream(
  existing: readonly ParsedComposerReference[],
  extra: ComposerDraftStream,
): {
  refs: ComposerReference[];
  segments: string[];
  firstDuplicateIndex: number;
} {
  const existingIndexByHref = new Map<string, number>();
  existing.forEach((ref, idx) => {
    if (!existingIndexByHref.has(ref.href)) existingIndexByHref.set(ref.href, idx);
  });
  const seenNew = new Set<string>();
  const keptRefs: ComposerReference[] = [];
  const keptSegments: string[] = [extra.segments[0] ?? ''];
  let firstDuplicateIndex = -1;

  for (let i = 0; i < extra.references.length; i++) {
    const ref = extra.references[i]!;
    const nextSeg = extra.segments[i + 1] ?? '';
    const existingIdx = existingIndexByHref.get(ref.href);
    if (existingIdx !== undefined || seenNew.has(ref.href)) {
      if (firstDuplicateIndex < 0 && existingIdx !== undefined) {
        firstDuplicateIndex = existingIdx;
      }
      const lastIdx = keptSegments.length - 1;
      keptSegments[lastIdx] = joinNonEmpty(keptSegments[lastIdx]!, nextSeg);
      continue;
    }
    seenNew.add(ref.href);
    keptRefs.push(ref);
    keptSegments.push(nextSeg);
  }

  return { refs: keptRefs, segments: keptSegments, firstDuplicateIndex };
}

/**
 * 向有序流中插入引用或文本，并返回插入后应当聚焦的段落与光标位置。
 */
export function insertIntoReferenceDraft(
  current: ComposerDraftStream,
  fill: string,
  cursor?: DraftInsertCursor | null,
): { stream: ComposerDraftStream; focus: DraftInsertFocus } {
  const extra = parseReferenceDraft(fill);

  // 纯文本 fill：追加到最后一段，保证既有非引用插入行为不变
  if (extra.references.length === 0) {
    const lastIdx = current.segments.length - 1;
    const prevLast = current.segments[lastIdx] ?? '';
    const extraText = extra.segments[0] ?? '';
    if (!extraText.trim()) {
      return {
        stream: current,
        focus: { segmentIndex: lastIdx, caret: prevLast.length },
      };
    }
    const nextLast = prevLast.trim()
      ? `${prevLast.replace(/\s+$/, '')}\n\n${extraText}`
      : extraText;
    const nextSegments = [...current.segments.slice(0, lastIdx), nextLast];
    return {
      stream: { segments: nextSegments, references: current.references },
      focus: { segmentIndex: lastIdx, caret: nextLast.length },
    };
  }

  const deduped = deduplicateExtraStream(current.references, extra);
  const hasExtraProse = deduped.segments.some((s) => s.trim().length > 0);

  // 全部重复且无新正文：保持草稿不动，焦点切到已有引用后的评论区
  if (deduped.refs.length === 0 && !hasExtraProse) {
    const targetSeg =
      deduped.firstDuplicateIndex >= 0
        ? deduped.firstDuplicateIndex + 1
        : current.segments.length - 1;
    return {
      stream: current,
      focus: {
        segmentIndex: targetSeg,
        caret: (current.segments[targetSeg] ?? '').length,
      },
    };
  }

  // 兼容：尚未有任何引用时，先写完问题再挂载纯文件链接（且未在正文中间拆分）则把文件链接放在问题前面
  if (
    current.references.length === 0 &&
    deduped.refs.length > 0 &&
    deduped.refs.every((r) => !r.quote) &&
    !hasExtraProse &&
    (!cursor || (cursor.segmentIndex === 0 && cursor.start >= (current.segments[0] ?? '').length))
  ) {
    const prose = current.segments[0] ?? '';
    const nextSegments = [...deduped.segments.slice(0, -1), prose];
    return {
      stream: {
        segments: nextSegments,
        references: assignReferenceIds(deduped.refs),
      },
      focus: {
        segmentIndex: deduped.refs.length,
        caret: prose.length,
      },
    };
  }

  const hasValidCursor =
    cursor != null && cursor.segmentIndex >= 0 && cursor.segmentIndex < current.segments.length;
  const segIdx = hasValidCursor ? cursor.segmentIndex : current.segments.length - 1;
  const targetSeg = current.segments[segIdx] ?? '';
  const start = hasValidCursor
    ? Math.max(0, Math.min(cursor.start, targetSeg.length))
    : targetSeg.length;
  const end = hasValidCursor
    ? Math.max(start, Math.min(cursor.end ?? start, targetSeg.length))
    : targetSeg.length;

  const rawBefore = targetSeg.slice(0, start);
  const rawAfter = targetSeg.slice(end);
  const before = rawBefore.trim() ? rawBefore.replace(/\n+$/, '') : '';
  const after = rawAfter.trim() ? rawAfter.replace(/^\n+/, '') : '';

  if (deduped.refs.length === 0) {
    const inserted = (deduped.segments[0] ?? '').trim();
    const withBefore = joinNonEmpty(before, inserted);
    const merged = joinNonEmpty(withBefore, after);
    const nextSegments = [
      ...current.segments.slice(0, segIdx),
      merged,
      ...current.segments.slice(segIdx + 1),
    ];
    return {
      stream: { segments: nextSegments, references: current.references },
      focus: { segmentIndex: segIdx, caret: withBefore.length },
    };
  }

  const mergedHead = joinNonEmpty(before, deduped.segments[0] ?? '');
  const tailText = deduped.segments[deduped.refs.length] ?? '';
  const mergedTail = joinNonEmpty(tailText, after);
  const nextSegments = [
    ...current.segments.slice(0, segIdx),
    mergedHead,
    ...deduped.segments.slice(1, -1),
    mergedTail,
    ...current.segments.slice(segIdx + 1),
  ];
  const nextRefs = assignReferenceIds([
    ...current.references.slice(0, segIdx),
    ...deduped.refs,
    ...current.references.slice(segIdx),
  ]);

  return {
    stream: { segments: nextSegments, references: nextRefs },
    focus: {
      segmentIndex: segIdx + deduped.refs.length,
      caret: tailText.length,
    },
  };
}

/** 更新某个指定文本段；如果文本里直接包含新引用块/文件链接则就地展开并去重 */
export function updateReferenceDraftSegment(
  current: ComposerDraftStream,
  segmentIndex: number,
  next: SetStateAction<string>,
): ComposerDraftStream {
  if (segmentIndex < 0 || segmentIndex >= current.segments.length) return current;
  const prevValue = current.segments[segmentIndex] ?? '';
  const nextValue = typeof next === 'function' ? next(prevValue) : next;
  if (nextValue === prevValue) return current;

  const parsed = parseReferenceDraft(nextValue);
  if (parsed.references.length === 0) {
    const nextSegments = [...current.segments];
    nextSegments[segmentIndex] = nextValue;
    return { segments: nextSegments, references: current.references };
  }

  // 与当前流中已有的引用去重，保留原流所有引用，将当前段按 parsed 就地展开
  const deduped = deduplicateExtraStream(current.references, parsed);
  const nextSegments = [
    ...current.segments.slice(0, segmentIndex),
    ...deduped.segments,
    ...current.segments.slice(segmentIndex + 1),
  ];
  const nextRefs = assignReferenceIds([
    ...current.references.slice(0, segmentIndex),
    ...deduped.refs,
    ...current.references.slice(segmentIndex),
  ]);
  return { segments: nextSegments, references: nextRefs };
}

/** 从有序流中删除指定引用，并合并其前后的文本段，避免评论丢失 */
export function removeReferenceFromDraft(
  current: ComposerDraftStream,
  idOrHref: string,
): ComposerDraftStream {
  let idx = current.references.findIndex((item) => item.id === idOrHref);
  if (idx < 0) idx = current.references.findIndex((item) => item.href === idOrHref);
  if (idx < 0) return current;

  const merged = joinNonEmpty(current.segments[idx] ?? '', current.segments[idx + 1] ?? '');
  const nextSegments = [
    ...current.segments.slice(0, idx),
    merged,
    ...current.segments.slice(idx + 2),
  ];
  const nextRefs = assignReferenceIds([
    ...current.references.slice(0, idx),
    ...current.references.slice(idx + 1),
  ]);
  return { segments: nextSegments, references: nextRefs };
}

/** 兼容旧调用方：剥离出文本与去重后的引用列表 */
export function splitReferenceDraft(value: string): {
  text: string;
  references: ComposerReference[];
} {
  const stream = parseReferenceDraft(value);
  if (stream.references.length === 0) {
    return { text: value, references: [] };
  }
  const text = stream.segments.filter((s) => s.length > 0).join('\n\n');
  const unique = new Map<string, ComposerReference>();
  for (const ref of stream.references) {
    if (!unique.has(ref.href)) {
      unique.set(ref.href, {
        href: ref.href,
        label: ref.label,
        markdown: ref.markdown,
        ...(ref.quote ? { quote: ref.quote } : {}),
      });
    }
  }
  return {
    text,
    references: [...unique.values()],
  };
}

/** 兼容旧调用方：将引用列表拼到文本前 */
export function joinReferenceDraft(references: ComposerReference[], text: string): string {
  const unique = [...new Map(references.map((item) => [item.href, item])).values()];
  // 引用块后面要空一行（否则下一行会被并进引用里）
  const sep = unique.some((item) => item.quote) ? '\n\n' : '\n';
  return unique.length ? `${unique.map((item) => item.markdown).join(sep)}\n\n${text}` : text;
}

/** 草稿存储保持有序 Markdown；主输入框与各评论区按流分段编辑 */
export function useReferenceDraft(raw: string, setRaw: Dispatch<SetStateAction<string>>) {
  const stream = useMemo(() => parseReferenceDraft(raw), [raw]);
  const text = stream.segments[stream.segments.length - 1] ?? '';
  return {
    segments: stream.segments,
    references: stream.references,
    text,
    serialized: serializeReferenceDraft(stream),
    setSegmentText: (segmentIndex: number, next: SetStateAction<string>) =>
      setRaw((previous) =>
        serializeReferenceDraft(
          updateReferenceDraftSegment(parseReferenceDraft(previous), segmentIndex, next),
        ),
      ),
    setText: (next: SetStateAction<string>) =>
      setRaw((previous) => {
        const current = parseReferenceDraft(previous);
        return serializeReferenceDraft(
          updateReferenceDraftSegment(current, current.segments.length - 1, next),
        );
      }),
    insert: (
      fill: string,
      cursor?: DraftInsertCursor | null,
      onFocus?: (focus: DraftInsertFocus) => void,
    ) =>
      setRaw((previous) => {
        const result = insertIntoReferenceDraft(parseReferenceDraft(previous), fill, cursor);
        onFocus?.(result.focus);
        return serializeReferenceDraft(result.stream);
      }),
    append: (fill: string) =>
      setRaw((previous) =>
        serializeReferenceDraft(
          insertIntoReferenceDraft(parseReferenceDraft(previous), fill).stream,
        ),
      ),
    remove: (idOrHref: string) =>
      setRaw((previous) =>
        serializeReferenceDraft(removeReferenceFromDraft(parseReferenceDraft(previous), idOrHref)),
      ),
  };
}
