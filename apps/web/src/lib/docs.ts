import { parseSheet, type SheetPart } from '../../../../shared/homework';
import { lectureMarkdown } from '../../../../shared/lecture';
import { bibtexEntry, draftMarkdown, findReferences, makeCiteKey } from '../../../../shared/references';
import { createDocument, type DocumentAnswer, putSyncBlob, type SyncFiles } from './api';
import { idKey } from './ids';
import { prepareImage } from './images';
import { commitOnHead } from './paper-live';
import type { Db } from './query';

/**
 * Documents: everything the student writes (docs/documents.md). A document is
 * a synced paper: files, revisions and live text, in Markdown, LaTeX or
 * Typst. Homework is a Markdown document beside its exercise sheet.
 */

export type Engine = DocumentAnswer['engine'];
export type Kind = DocumentAnswer['kind'];

/** Each format's entry file. */
export const ENTRY: Record<Engine, string> = { markdown: 'main.md', latex: 'main.tex', typst: 'main.typ' };
export const ENGINE_LABEL: Record<Engine, string> = { markdown: 'Markdown', latex: 'LaTeX', typst: 'Typst' };

const LATEX_START =
  '\\documentclass{article}\n\\usepackage{natbib}\n\n\\title{}\n\\author{}\n\n\\begin{document}\n\\maketitle\n\n\n\n\\bibliographystyle{plainnat}\n\\bibliography{references}\n\\end{document}\n';
const TYPST_START = '#set page(paper: "a4")\n#set text(lang: "en")\n\n= Title\n\n';
/** A new document's first text, by format. */
const START: Record<Engine, string> = { markdown: '', latex: LATEX_START, typst: TYPST_START };

/** A new document filed under `course`: its entry file, or the `files` given. Answers its key. */
export async function newDocument(
  db: Db,
  input: { engine: Engine; name?: string; course?: string | null; source?: string | null; kind?: Kind; files?: Record<string, string> },
): Promise<string> {
  const main = ENTRY[input.engine];
  const files = input.files ?? { [main]: START[input.engine] };
  if (input.engine === 'latex' && !files['references.bib']) files['references.bib'] = '';
  const made = await createDocument(db, {
    name: input.name?.trim() || 'Untitled',
    engine: input.engine,
    main,
    kind: input.kind,
    course: input.course ?? null,
    source: input.source ?? null,
    files,
  });
  return idKey(made.id);
}

// ── From a material ───────────────────────────────────────────────────────

type MaterialRow = { id: string; course: string; title: string; kind: string; content: string };

/**
 * A document started from a material: a LaTeX material stays LaTeX, the rest
 * becomes a Markdown draft, and the papers its text mentions go into
 * `references.bib` with cite keys.
 */
export async function documentFromMaterial(db: Db, material: MaterialRow): Promise<string> {
  if (material.kind === 'tex') {
    return newDocument(db, {
      engine: 'latex',
      name: material.title,
      course: material.course,
      source: material.id,
      files: { 'main.tex': material.content, 'references.bib': '' },
    });
  }
  const markdown = draftMarkdown(lectureMarkdown(material.kind, material.content));
  const keys: string[] = [];
  const entries = findReferences(markdown).map((ref) => {
    const key = makeCiteKey(ref, keys);
    keys.push(key);
    return bibtexEntry({ key, title: ref.title, authors: ref.authors, year: ref.year, url: ref.url });
  });
  return newDocument(db, {
    engine: 'markdown',
    name: material.title,
    course: material.course,
    source: material.id,
    files: { 'main.md': markdown, ...(entries.length ? { 'references.bib': `${entries.join('\n\n')}\n` } : {}) },
  });
}

// ── Homework ──────────────────────────────────────────────────────────────

/** What the sheet says about one part (shared/homework.ts), as `parts.json` keeps it. */
export type SheetPartInfo = SheetPart;

/** The line that opens a part's answer in homework's `main.md`. */
export const PART_LINE = /^<!-- part ([^\s>]+) -->$/;
export const partMarker = (key: string) => `<!-- part ${key} -->`;

/** The parts in `parts.json`, by key. Anything unreadable is no parts. */
export function readParts(json: string | null | undefined): Map<string, SheetPartInfo> {
  try {
    const list = JSON.parse(json ?? '[]') as SheetPartInfo[];
    return new Map(Array.isArray(list) ? list.filter((p) => typeof p?.key === 'string').map((p) => [p.key, p]) : []);
  } catch {
    return new Map();
  }
}

/** Homework's answers as one text per part, in order: what each marker opens, up to the next. */
export function answersByPart(text: string): { key: string | null; answer: string }[] {
  const out: { key: string | null; answer: string }[] = [];
  let current: { key: string | null; lines: string[] } = { key: null, lines: [] };
  for (const line of text.split('\n')) {
    const m = PART_LINE.exec(line);
    if (!m) {
      current.lines.push(line);
      continue;
    }
    out.push({ key: current.key, answer: current.lines.join('\n').trim() });
    current = { key: m[1], lines: [] };
  }
  out.push({ key: current.key, answer: current.lines.join('\n').trim() });
  return out.filter((p) => p.key !== null || p.answer);
}

/** Starts answering an exercise sheet: a homework document with an empty answer per part. */
export async function homeworkFromSheet(db: Db, sheet: MaterialRow): Promise<string> {
  const parts = parseSheet(lectureMarkdown(sheet.kind, sheet.content));
  const main = parts.length ? parts.map((p) => `${partMarker(p.key)}\n\n`).join('') : '';
  return newDocument(db, {
    engine: 'markdown',
    kind: 'homework',
    name: sheet.title,
    course: sheet.course,
    source: sheet.id,
    files: { 'main.md': main, 'parts.json': `${JSON.stringify(parts, null, 2)}\n` },
  });
}

// ── Images ────────────────────────────────────────────────────────────────

const hex = (bytes: ArrayBuffer) => [...new Uint8Array(bytes)].map((b) => b.toString(16).padStart(2, '0')).join('');

/**
 * Stores an image in the document, under `images/`, as a revision on the
 * head, and answers its path. JPEG and PNG stay as they are; other kinds
 * (HEIC) become JPEG.
 */
export async function addImage(
  db: Db,
  documentId: string,
  head: () => { id: string; files: SyncFiles } | null,
  file: File,
): Promise<{ path: string; bytes: Uint8Array<ArrayBuffer> }> {
  const blob = await prepareImage(file);
  const bytes = new Uint8Array(await blob.arrayBuffer());
  const sha256 = hex(await crypto.subtle.digest('SHA-256', bytes));
  const extension = blob.type === 'image/png' ? 'png' : blob.type === 'image/gif' ? 'gif' : blob.type === 'image/webp' ? 'webp' : 'jpg';
  const stem = file.name.replace(/\.[^.]+$/, '').replace(/[^\w-]+/g, '-').replace(/^-+|-+$/g, '').slice(0, 40) || 'image';
  const path = `images/${stem}-${sha256.slice(0, 8)}.${extension}`;
  await putSyncBlob(db, sha256, bytes);
  await commitOnHead(db, documentId, head(), async (files) => (files[path] ? null : { ...files, [path]: { sha256, size: bytes.byteLength } }), `Image ${path}`);
  return { path, bytes };
}

/** Image files of a document, by path. */
export const isImagePath = (path: string) => /\.(png|jpe?g|gif|webp|svg)$/i.test(path);
