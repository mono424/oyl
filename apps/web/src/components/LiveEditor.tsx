import { createEffect, on, onCleanup, onMount } from 'solid-js';
import { basicSetup, EditorView } from 'codemirror';
import {
  Annotation,
  Compartment,
  EditorSelection,
  EditorState,
  type Extension,
  Facet,
  type Range,
  type StateCommand,
  StateField,
  Transaction,
} from '@codemirror/state';
import { Decoration, type DecorationSet, dropCursor, keymap, WidgetType } from '@codemirror/view';
import { defaultKeymap, history, historyKeymap, indentLess, indentMore } from '@codemirror/commands';
import { HighlightStyle, StreamLanguage, syntaxHighlighting, type StringStream } from '@codemirror/language';
import { stex } from '@codemirror/legacy-modes/mode/stex';
import { tags } from '@lezer/highlight';
import { citations, citationSyntax, type CiteStyle, type Paper, texCitations, updatePapers } from '../lib/citations';
import { sourceLanguage } from '../lib/cloud-papers';
import { addImagesAt, guardFileDrops, imagesOf, isFileDrag, uploadsField } from '../lib/editor-images';
import { liveMarkdown } from '../lib/live-markdown';
import { LIVE_FIELD, type LoroDoc } from '../lib/paper-live';
import { PART_LINE, type SheetPartInfo } from '../lib/docs';
import { textEdits } from '../lib/text-edits';

/**
 * The one editor of a document's text (docs/documents.md). A live file is
 * bound to its Loro document (lib/paper-live.ts): every keystroke goes into
 * it, and what the Mac, ChatGPT or another browser writes comes in where it
 * changed, so the cursor and selection stay where they are. Any other text
 * (an older revision) is read-only.
 *
 * Markdown renders as it is typed (lib/live-markdown.ts), with `[@key]`
 * citations from the document's bibliography and pasted or dropped images.
 * Homework is Markdown whose parts open with a marker line
 * (`<!-- part 1.b -->`): each shows as its part's heading, and the part under
 * the cursor is reported, for the sheet beside it. LaTeX and Typst are
 * highlighted source, LaTeX with `\cite{` completion. Loaded on demand, with
 * CodeMirror. Mount it per file.
 */

const highlight = HighlightStyle.define([
  { tag: [tags.keyword, tags.tagName], color: 'var(--accent)' },
  { tag: [tags.bracket, tags.squareBracket], color: 'var(--muted)' },
  { tag: tags.comment, color: 'var(--faint)', fontStyle: 'italic' },
  { tag: [tags.string, tags.atom, tags.number, tags.labelName], color: 'var(--muted)' },
  { tag: tags.link, color: 'var(--accent)' },
  { tag: tags.heading, color: 'var(--fg)', fontWeight: '600' },
  { tag: tags.variableName, color: 'var(--fg)' },
]);

interface TypstState {
  math: boolean;
  raw: boolean;
  comment: boolean;
}

/** Enough of Typst to read it: comments, `#` code, headings, math, strings, raw blocks, references and labels. */
const typst = StreamLanguage.define<TypstState>({
  name: 'typst',
  startState: () => ({ math: false, raw: false, comment: false }),
  token(stream: StringStream, state: TypstState) {
    if (state.comment) {
      if (stream.skipTo('*/')) {
        stream.pos += 2;
        state.comment = false;
      } else stream.skipToEnd();
      return 'comment';
    }
    if (state.raw) {
      if (stream.skipTo('```')) {
        stream.pos += 3;
        state.raw = false;
      } else stream.skipToEnd();
      return 'string';
    }
    if (stream.match('//')) {
      stream.skipToEnd();
      return 'comment';
    }
    if (stream.match('/*')) {
      state.comment = true;
      return 'comment';
    }
    if (stream.match('```')) {
      state.raw = true;
      return 'string';
    }
    if (stream.match('$')) {
      state.math = !state.math;
      return 'bracket';
    }
    if (state.math) {
      if (stream.match(/^[A-Za-z]+/)) return 'atom';
      stream.next();
      return null;
    }
    if (stream.sol() && stream.match(/^\s*=+\s.*/)) return 'heading';
    if (stream.match(/^#[A-Za-z_][\w-]*/)) return 'keyword';
    if (stream.match(/^"(?:[^"\\]|\\.)*"?/)) return 'string';
    if (stream.match(/^`[^`]*`?/)) return 'string';
    if (stream.match(/^@[\w:.-]*\w/)) return 'link';
    if (stream.match(/^<[\w:.-]+>/)) return 'labelName';
    if (stream.match(/^\d+(?:\.\d+)?(?:pt|mm|cm|in|em|fr|deg|rad|%)?/)) return 'number';
    stream.next();
    return null;
  },
});

/** Changes that came from the document (other writers), not typed here. */
const synced = Annotation.define<boolean>();
/** The origin of this editor's commits to the document. */
export const EDITOR_ORIGIN = 'oyl-editor';

// ── Markdown ──────────────────────────────────────────────────────────────

/** `**`, `*` or `$` around the selection, or out of it when it is wrapped already. */
const toggleWrap =
  (mark: string): StateCommand =>
  ({ state, dispatch }) => {
    const range = state.selection.main;
    if (range.empty) return false;
    const n = mark.length;
    const before = state.sliceDoc(range.from - n, range.from);
    const after = state.sliceDoc(range.to, range.to + n);
    if (before === mark && after === mark) {
      dispatch(
        state.update({
          changes: [
            { from: range.from - n, to: range.from },
            { from: range.to, to: range.to + n },
          ],
          selection: EditorSelection.range(range.from - n, range.to - n),
        }),
      );
    } else {
      dispatch(
        state.update({
          changes: [
            { from: range.from, insert: mark },
            { from: range.to, insert: mark },
          ],
          selection: EditorSelection.range(range.from + n, range.to + n),
        }),
      );
    }
    return true;
  };

const inList = (state: EditorState) => /^\s*([-*+]|\d+[.)])\s/.test(state.doc.lineAt(state.selection.main.head).text);

// ── Homework parts ────────────────────────────────────────────────────────

/** What the sheet says about each part, by key. */
const partsFacet = Facet.define<ReadonlyMap<string, SheetPartInfo>, ReadonlyMap<string, SheetPartInfo>>({
  combine: (values) => values[0] ?? new Map(),
});

class PartHeading extends WidgetType {
  constructor(
    readonly key: string,
    readonly part: SheetPartInfo | undefined,
    readonly opensQuestion: boolean,
  ) {
    super();
  }
  eq(other: PartHeading) {
    return other.key === this.key && other.opensQuestion === this.opensQuestion && JSON.stringify(other.part) === JSON.stringify(this.part);
  }
  toDOM() {
    const el = document.createElement('div');
    el.className = `cm-doc-part${this.opensQuestion ? ' cm-doc-part-question' : ''}`;
    const p = this.part;
    if (this.opensQuestion) {
      const q = document.createElement('div');
      q.className = 'cm-doc-part-title';
      q.textContent = p ? `Question ${p.question}${p.questionTitle ? `: ${p.questionTitle}` : ''}` : `Part ${this.key}`;
      el.append(q);
    }
    if (p?.label || p?.points != null) {
      const label = document.createElement('div');
      label.className = 'cm-doc-part-label';
      label.textContent = [p?.label, p?.points != null ? `${p.points} ${p.points === 1 ? 'point' : 'points'}` : null].filter(Boolean).join(' · ');
      el.append(label);
    }
    return el;
  }
  ignoreEvent() {
    return false;
  }
}

/** The marker lines (`<!-- part 1.b -->`) as their parts' headings. */
function partHeadings(state: EditorState): DecorationSet {
  const parts = state.facet(partsFacet);
  const out: Range<Decoration>[] = [];
  let question: string | null = null;
  for (let n = 1; n <= state.doc.lines; n++) {
    const line = state.doc.line(n);
    const m = PART_LINE.exec(line.text);
    if (!m) continue;
    const part = parts.get(m[1]);
    const q = part?.question ?? m[1].split('.')[0];
    out.push(Decoration.replace({ widget: new PartHeading(m[1], part, q !== question), block: true }).range(line.from, line.to));
    question = q;
  }
  return Decoration.set(out);
}

const partField = StateField.define<DecorationSet>({
  create: partHeadings,
  update: (value, tr) => (tr.docChanged || tr.startState.facet(partsFacet) !== tr.state.facet(partsFacet) ? partHeadings(tr.state) : value),
  provide: (f) => [EditorView.decorations.from(f), EditorView.atomicRanges.of((v) => v.state.field(f))],
});

/** The part the position is in: the last marker at or before it. */
export function partAt(state: EditorState, pos: number): string | null {
  for (let n = state.doc.lineAt(pos).number; n >= 1; n--) {
    const m = PART_LINE.exec(state.doc.line(n).text);
    if (m) return m[1];
  }
  return null;
}

// ── The editor ────────────────────────────────────────────────────────────

export default function LiveEditor(props: {
  path: string;
  /** A live file: its Loro document, kept in step with everyone writing it. */
  live?: LoroDoc;
  /** Otherwise the text shown, read-only. */
  text?: string;
  /** The document's bibliography, offered in citations (Markdown and LaTeX, live files). */
  papers?: () => readonly Paper[];
  citeStyle?: () => CiteStyle;
  /** Stores a pasted or dropped image in the document and answers its Markdown, or null. */
  onImage?: (file: File) => Promise<string | null>;
  /** Homework: what the sheet says about each part, and the part under the cursor. */
  parts?: () => ReadonlyMap<string, SheetPartInfo>;
  onPart?: (key: string | null) => void;
  /** Something was typed. */
  onEdit?: () => void;
  label: string;
}) {
  let host!: HTMLDivElement;
  const lang = sourceLanguage(props.path);
  const md = /\.(md|markdown)$/i.test(props.path);

  onMount(() => {
    const doc = props.live;
    const text = doc?.getText(LIVE_FIELD);
    const writable = Boolean(doc && text);
    let alive = true;
    const parts = new Compartment();

    const upload = (view: EditorView, pos: number, files: File[]) => {
      if (props.onImage) addImagesAt(view, pos, files, props.onImage, () => alive);
    };

    const markdownMode: Extension[] = [
      history(),
      dropCursor(),
      liveMarkdown([citationSyntax]),
      writable ? citations(() => undefined) : [],
      uploadsField,
      parts.of(partsFacet.of(props.parts?.() ?? new Map())),
      partField,
      keymap.of([
        { key: 'Tab', run: (v) => inList(v.state) && indentMore(v) },
        { key: 'Shift-Tab', run: (v) => inList(v.state) && indentLess(v) },
        { key: 'Mod-b', run: toggleWrap('**') },
        { key: 'Mod-i', run: toggleWrap('*') },
        ...historyKeymap,
        ...defaultKeymap,
      ]),
      // `$` around a selection makes it a formula.
      EditorView.inputHandler.of((v, _from, _to, typed) => typed === '$' && !v.state.selection.main.empty && toggleWrap('$')(v)),
      EditorView.domEventHandlers({
        paste(e, v) {
          const files = imagesOf(e.clipboardData);
          if (!files.length || !props.onImage) return false;
          e.preventDefault();
          upload(v, v.state.selection.main.head, files);
          return true;
        },
        dragover(e) {
          if (!isFileDrag(e) || !props.onImage) return false;
          e.preventDefault();
          if (e.dataTransfer) e.dataTransfer.dropEffect = 'copy';
          return true;
        },
        drop(e, v) {
          const files = imagesOf(e.dataTransfer);
          if (!files.length || !props.onImage) return false;
          e.preventDefault();
          upload(v, v.posAtCoords({ x: e.clientX, y: e.clientY }) ?? v.state.doc.length, files);
          return true;
        },
      }),
      EditorView.updateListener.of((u) => {
        if (!props.onPart || (!u.selectionSet && !u.docChanged)) return;
        props.onPart(partAt(u.state, u.state.selection.main.head));
      }),
    ];
    const sourceMode: Extension[] = [
      basicSetup,
      lang === 'latex' ? StreamLanguage.define(stex) : lang === 'typst' ? typst : [],
      lang === 'latex' && writable ? texCitations() : [],
      syntaxHighlighting(highlight),
    ];

    const extensions: Extension[] = [
      md ? markdownMode : sourceMode,
      // Lines end at \n only, as in the document: a \r stays a character of
      // its line, so positions here and in the document are the same.
      EditorState.lineSeparator.of('\n'),
      EditorView.lineWrapping,
      EditorView.contentAttributes.of({ 'aria-label': writable ? props.label : `${props.label}, read-only`, spellcheck: writable ? 'true' : 'false' }),
      doc && text
        ? EditorView.updateListener.of((u) => {
            if (!u.docChanged || u.transactions.every((t) => t.annotation(synced))) return;
            // Into the document at once, change by change, so it always holds what is shown.
            let shift = 0;
            u.changes.iterChanges((fromA, toA, _fromB, _toB, inserted) => {
              const at = fromA + shift;
              if (toA > fromA) text.delete(at, toA - fromA);
              const insert = inserted.toString();
              if (insert) text.insert(at, insert);
              shift += insert.length - (toA - fromA);
            });
            doc.commit({ origin: EDITOR_ORIGIN });
            props.onEdit?.();
          })
        : [EditorState.readOnly.of(true), EditorView.editable.of(false)],
    ];
    const view = new EditorView({ parent: host, state: EditorState.create({ doc: text ? text.toString() : (props.text ?? ''), extensions }) });
    if (md) onCleanup(guardFileDrops(view));
    onCleanup(() => {
      alive = false;
      view.destroy();
    });

    if (props.parts) {
      createEffect(on(props.parts, (next) => view.dispatch({ effects: parts.reconfigure(partsFacet.of(next)) }), { defer: true }));
      props.onPart?.(partAt(view.state, view.state.selection.main.head));
    }
    if (doc && text) {
      // What others wrote (or the page, restoring a revision), put in where it
      // changed, so a cursor elsewhere stays put. The document holds everything
      // typed here already, so the difference is theirs.
      const reconcile = () => {
        if (view.composing) return void setTimeout(reconcile, 50);
        const next = text.toString();
        const shown = view.state.doc.toString();
        if (next !== shown) view.dispatch({ changes: textEdits(shown, next), annotations: [synced.of(true), Transaction.addToHistory.of(false)] });
      };
      const unsubscribe = doc.subscribe((batch) => {
        if (batch.origin !== EDITOR_ORIGIN) queueMicrotask(reconcile);
      });
      onCleanup(unsubscribe);
      if ((lang === 'latex' || md) && props.papers) {
        createEffect(() => updatePapers(view, props.papers!(), props.citeStyle?.() ?? (md ? 'author-year' : 'numeric')));
      }
    } else {
      createEffect(on(() => props.text ?? '', (next) => view.dispatch({ changes: { from: 0, to: view.state.doc.length, insert: next } }), { defer: true }));
    }
  });

  return <div ref={host} class={md ? 'answer-editor document-editor h-full min-h-0 min-w-0' : 'tex-editor flat h-full min-h-0 min-w-0'} />;
}
