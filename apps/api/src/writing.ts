import { parseSheet, type SheetPart } from '../../../shared/homework';
import { lectureMarkdown } from '../../../shared/lecture';
import { bibtexEntry, draftMarkdown, findReferences, makeCiteKey } from '../../../shared/references';
import type { Caller, Env } from './env';
import { bytesEntry, commitFiles, type LiveFileRow, readLiveText, textEntry, writeLiveText } from './live-text';
import { BadRequest, NotFound, Surreal, UserError, recordId } from './surreal';
import { blobBytes, createPaper, ensureLiveFiles, type FileEntry, isLivePath, listRevisions, MAX_LIVE_BYTES, readHead, readRevision, updatePaper, utf8Text } from './sync';

/**
 * Documents for ChatGPT (docs/documents.md): read, start, write and edit
 * them, answer homework part by part, keep their bibliography and images,
 * and go back in their history. Text is written live (live-text.ts), so it
 * shows in the student's editor as it lands; every write also becomes a
 * revision by `agent`.
 */

export type Format = 'markdown' | 'latex' | 'typst';
const ENTRY: Record<Format, string> = { markdown: 'main.md', latex: 'main.tex', typst: 'main.typ' };
const LATEX_START =
  '\\documentclass{article}\n\\usepackage{natbib}\n\n\\title{}\n\\author{}\n\n\\begin{document}\n\\maketitle\n\n\n\n\\bibliographystyle{plainnat}\n\\bibliography{references}\n\\end{document}\n';
const TYPST_START = '#set page(paper: "a4")\n#set text(lang: "en")\n\n= Title\n\n';
const START: Record<Format, string> = { markdown: '', latex: LATEX_START, typst: TYPST_START };

/** The line that opens a part's answer in homework's `main.md`. */
const PART_LINE = /^<!-- part ([^\s>]+) -->$/;
const partMarker = (key: string) => `<!-- part ${key} -->`;

export interface DocumentLinks {
  app: string;
}

interface DocRow {
  id: string;
  name: string;
  engine: Format;
  main: string;
  kind?: 'document' | 'homework' | null;
  course?: string | null;
  source?: string | null;
  head?: string | null;
  updated_at?: string;
}

const url = (links: DocumentLinks, id: string) => `${links.app}/documents/${id.slice(id.indexOf(':') + 1)}`;

/** One of the owner's documents that is not removed, or 404. */
async function ownedDoc(env: Env, owner: string, raw: unknown): Promise<DocRow> {
  const id = recordId('paper_sync', raw);
  const row = await Surreal.system(env).query<DocRow | null>(
    'RETURN (SELECT * FROM type::record($id) WHERE owner = type::record($owner) AND deleted_at = NONE)[0]',
    { id, owner },
  );
  if (!row) throw new NotFound('Document not found. Its id looks like paper_sync:...; get_document lists them.');
  return row;
}

/** The documents of a course, or all of them, newest change first. */
export async function listDocuments(env: Env, owner: string, links: DocumentLinks, courseId: string | null) {
  const course = courseId ? recordId('course', courseId) : null;
  const rows = await Surreal.system(env).query<DocRow[]>(
    `SELECT id, name, engine, kind, course, source, updated_at FROM paper_sync
     WHERE owner = type::record($owner) AND deleted_at = NONE${course ? ' AND course = type::record($course)' : ''}
     ORDER BY updated_at DESC LIMIT 200`,
    { owner, course },
  );
  return (rows ?? []).map((d) => ({
    id: d.id,
    name: d.name,
    format: d.engine,
    kind: d.kind ?? 'document',
    course: d.course ?? null,
    source: d.source ?? null,
    updated: d.updated_at,
    url: url(links, d.id),
  }));
}

// ── Texts ─────────────────────────────────────────────────────────────────

/** The live file of `path`, its rows made when missing; null for a file written through revisions only. */
async function liveFile(env: Env, owner: string, docId: string, path: string): Promise<LiveFileRow | null> {
  const rows = await ensureLiveFiles(env, owner, docId);
  return rows.find((r) => r.path === path) ?? null;
}

/** A file's text now: live when it is written live, else from the head. Null when it is not there or not text. */
async function fileText(env: Env, owner: string, docId: string, path: string, files: Record<string, FileEntry>): Promise<string | null> {
  const live = isLivePath(path) && files[path] && files[path].size <= MAX_LIVE_BYTES ? await liveFile(env, owner, docId, path) : null;
  if (live) return readLiveText(env, owner, live);
  const entry = files[path];
  if (!entry || entry.size > 4 * MAX_LIVE_BYTES) return null;
  const bytes = await blobBytes(env, owner, entry.sha256);
  return bytes ? utf8Text(bytes) : null;
}

const headFiles = async (env: Env, owner: string, docId: string) => (await readHead(env, owner, docId).catch(() => null))?.files ?? {};

/** What the sheet says about each part, from `parts.json`. */
function readParts(json: string | null): SheetPart[] {
  try {
    const list = JSON.parse(json ?? '[]') as SheetPart[];
    return Array.isArray(list) ? list.filter((p) => typeof p?.key === 'string') : [];
  } catch {
    return [];
  }
}

/** Homework's answers by part key, in the order of the text. */
function answersOf(text: string): Map<string | null, string> {
  const out = new Map<string | null, string>();
  let key: string | null = null;
  let lines: string[] = [];
  const close = () => {
    const answer = lines.join('\n').trim();
    if (key !== null || answer) out.set(key, answer);
  };
  for (const line of text.split('\n')) {
    const m = PART_LINE.exec(line);
    if (!m) {
      lines.push(line);
      continue;
    }
    close();
    key = m[1];
    lines = [];
  }
  close();
  return out;
}

/** The cite keys in a BibTeX text. */
const bibKeys = (bib: string) => [...bib.matchAll(/@\w+\s*\{\s*([^,\s]+)\s*,/g)].map((m) => m[1]);

/**
 * A document: its name, format, files and the text of one of them (the entry
 * file unless `path`), its references' cite keys, and for homework each part
 * of the sheet with its answer.
 */
export async function readDocument(env: Env, owner: string, links: DocumentLinks, raw: unknown, path?: string | null) {
  const doc = await ownedDoc(env, owner, raw);
  const files = await headFiles(env, owner, doc.id);
  const shown = path || doc.main;
  if (path && !files[path]) throw new NotFound(`${path} is not in the document. Its files: ${Object.keys(files).join(', ') || 'none'}.`);
  const text = await fileText(env, owner, doc.id, shown, files);
  const bib = files['references.bib'] ? await fileText(env, owner, doc.id, 'references.bib', files) : null;
  const out: Record<string, unknown> = {
    id: doc.id,
    name: doc.name,
    format: doc.engine,
    kind: doc.kind ?? 'document',
    course: doc.course ?? null,
    source: doc.source ?? null,
    url: url(links, doc.id),
    files: Object.entries(files).map(([p, f]) => ({ path: p, size: f.size })),
    file: shown,
    text: text ?? (files[shown] ? '(not text)' : ''),
    cite_keys: bib ? bibKeys(bib) : [],
    cite_as: doc.engine === 'latex' ? '\\cite{key}' : doc.engine === 'markdown' ? '[@key]' : '@key',
  };
  if (doc.kind === 'homework' && shown === doc.main) {
    const parts = readParts(await fileText(env, owner, doc.id, 'parts.json', files));
    const answers = answersOf(text ?? '');
    out.parts = parts.map((p) => ({
      part: p.key,
      question: p.question,
      ...(p.questionTitle ? { question_title: p.questionTitle } : {}),
      label: p.label,
      ...(p.points !== null ? { points: p.points } : {}),
      ...(p.page ? { page: p.page } : {}),
      prompt: p.prompt,
      ...(p.context ? { context: p.context } : {}),
      answer: answers.get(p.key) ?? '',
    }));
    delete out.text;
  }
  return out;
}

// ── Starting ──────────────────────────────────────────────────────────────

const caller = (owner: string): Caller => ({ userId: owner, token: '' });

async function ownedMaterial(env: Env, owner: string, raw: unknown) {
  const id = recordId('material', raw);
  const row = await Surreal.system(env).query<{ id: string; course: string; title: string; kind: string; content: string } | null>(
    'RETURN (SELECT id, course, title, kind, content FROM type::record($id) WHERE owner = type::record($owner))[0]',
    { id, owner },
  );
  if (!row) throw new NotFound('Material not found.');
  return row;
}

/**
 * A new document in a course with its first text, or one started from a
 * material: a LaTeX material stays LaTeX, the rest becomes a Markdown draft
 * with the papers it mentions in references.bib.
 */
export async function createDocument(
  env: Env,
  owner: string,
  links: DocumentLinks,
  input: { course_id?: string; name?: string; format?: Format; text?: string; from_material_id?: string },
) {
  let made;
  if (input.from_material_id) {
    const m = await ownedMaterial(env, owner, input.from_material_id);
    if (m.kind === 'tex') {
      made = await createPaper(env, caller(owner), {
        name: input.name || m.title, engine: 'latex', main: 'main.tex', course: m.course, source: m.id,
        files: { 'main.tex': m.content, 'references.bib': '' },
      });
    } else {
      const markdown = draftMarkdown(lectureMarkdown(m.kind, m.content));
      const keys: string[] = [];
      const entries = findReferences(markdown).map((ref) => {
        const key = makeCiteKey(ref, keys);
        keys.push(key);
        return bibtexEntry({ key, title: ref.title, authors: ref.authors, year: ref.year, url: ref.url });
      });
      made = await createPaper(env, caller(owner), {
        name: input.name || m.title, engine: 'markdown', main: 'main.md', course: m.course, source: m.id,
        files: { 'main.md': markdown, ...(entries.length ? { 'references.bib': `${entries.join('\n\n')}\n` } : {}) },
      });
    }
  } else {
    if (!input.course_id) throw new BadRequest('Give course_id (or from_material_id).');
    const format = input.format ?? 'markdown';
    const main = ENTRY[format];
    made = await createPaper(env, caller(owner), {
      name: input.name || 'Untitled', engine: format, main, course: input.course_id,
      files: { [main]: input.text ?? START[format], ...(format === 'latex' ? { 'references.bib': '' } : {}) },
    });
  }
  return readDocument(env, owner, links, made.paper.id);
}

/** Starts answering an exercise sheet: homework with an empty answer per part. A sheet that has one hands it back. */
export async function startHomework(env: Env, owner: string, links: DocumentLinks, materialId: string) {
  const sheet = await ownedMaterial(env, owner, materialId);
  const existing = await Surreal.system(env).query<string | null>(
    `RETURN (SELECT VALUE id FROM paper_sync WHERE owner = type::record($owner) AND source = type::record($sheet) AND kind = 'homework' AND deleted_at = NONE ORDER BY updated_at DESC LIMIT 1)[0]`,
    { owner, sheet: sheet.id },
  );
  if (existing) return { created: false, ...(await readDocument(env, owner, links, existing)) };
  const parts = parseSheet(lectureMarkdown(sheet.kind, sheet.content));
  const made = await createPaper(env, caller(owner), {
    name: sheet.title, engine: 'markdown', main: 'main.md', kind: 'homework', course: sheet.course, source: sheet.id,
    files: { 'main.md': parts.map((p) => `${partMarker(p.key)}\n\n`).join(''), 'parts.json': `${JSON.stringify(parts, null, 2)}\n` },
  });
  return { created: true, ...(await readDocument(env, owner, links, made.paper.id)) };
}

// ── Writing ───────────────────────────────────────────────────────────────

/**
 * Changes one text file live, then keeps it as a revision. A file the
 * document does not have yet is added (an empty one first, made live).
 */
async function changeFile(env: Env, owner: string, doc: DocRow, path: string, make: (text: string) => string | null, message: string) {
  let files = await headFiles(env, owner, doc.id);
  if (!files[path]) {
    if (!isLivePath(path)) throw new BadRequest(`${path} cannot be written as text: use a .md, .tex, .typ, .bib or .txt file.`);
    await commitFiles(env, owner, doc.id, async (head) => (head[path] ? null : { ...head, [path]: await textEntry(env, owner, '') }), `Added ${path}`);
    files = await headFiles(env, owner, doc.id);
  }
  const live = await liveFile(env, owner, doc.id, path);
  if (!live) throw new BadRequest(`${path} is not written live (too large, or not text).`);
  const result = await writeLiveText(env, owner, live, make);
  if (result.changed) {
    await commitFiles(env, owner, doc.id, async (head) => ({ ...head, [path]: await textEntry(env, owner, result.after) }), message);
  }
  return result;
}

/** Sets a file's whole text, or appends a paragraph. */
export async function writeText(env: Env, owner: string, raw: unknown, input: { text: string; mode?: 'replace' | 'append'; file?: string }) {
  const doc = await ownedDoc(env, owner, raw);
  const path = input.file || doc.main;
  const { after, changed } = await changeFile(
    env, owner, doc, path,
    (now) => (input.mode === 'append' ? `${now.replace(/\s+$/, '')}${now.trim() ? '\n\n' : ''}${input.text.trim()}\n` : input.text),
    `Written by the assistant`,
  );
  return { status: changed ? 'written' : 'unchanged', file: path, length: after.length };
}

/** Find and replace, in order; each old text must occur exactly once. */
export async function editText(env: Env, owner: string, raw: unknown, input: { edits: { old_text: string; new_text: string }[]; file?: string }) {
  const doc = await ownedDoc(env, owner, raw);
  const path = input.file || doc.main;
  const { after } = await changeFile(
    env, owner, doc, path,
    (now) => {
      let text = now;
      for (const [i, e] of input.edits.entries()) {
        const at = text.indexOf(e.old_text);
        if (at < 0) throw new UserError(`Edit ${i + 1}: old_text is not in ${path}. Read it again with get_document.`, 409);
        if (text.indexOf(e.old_text, at + 1) >= 0) throw new UserError(`Edit ${i + 1}: old_text occurs more than once in ${path}; include more around it.`, 409);
        text = text.slice(0, at) + e.new_text + text.slice(at + e.old_text.length);
      }
      return text;
    },
    `Edited by the assistant`,
  );
  return { status: 'edited', file: path, text: after };
}

/** Homework: sets or appends answers by part; a part not in the text yet goes at its end. */
export async function writeAnswers(env: Env, owner: string, raw: unknown, answers: { part: string; text: string; mode?: 'replace' | 'append' }[]) {
  const doc = await ownedDoc(env, owner, raw);
  if (doc.kind !== 'homework') throw new BadRequest('This document is not homework: use write_document or edit_document.');
  const files = await headFiles(env, owner, doc.id);
  const known = new Set(readParts(await fileText(env, owner, doc.id, 'parts.json', files)).map((p) => p.key));
  for (const a of answers) if (known.size && !known.has(a.part)) throw new BadRequest(`Part ${a.part} is not on the sheet. Its parts: ${[...known].join(', ')}.`);
  await changeFile(
    env, owner, doc, doc.main,
    (now) => {
      const lines = now.split('\n');
      for (const a of answers) {
        const start = lines.findIndex((l) => PART_LINE.exec(l)?.[1] === a.part);
        if (start < 0) {
          lines.push('', partMarker(a.part), '', a.text.trim(), '');
          continue;
        }
        let end = lines.findIndex((l, i) => i > start && PART_LINE.test(l));
        if (end < 0) end = lines.length;
        const current = lines.slice(start + 1, end).join('\n').trim();
        const next = a.mode === 'append' && current ? `${current}\n\n${a.text.trim()}` : a.text.trim();
        lines.splice(start + 1, end - start - 1, '', next, '');
      }
      return lines.join('\n');
    },
    answers.length === 1 ? `Answer to ${answers[0].part} by the assistant` : 'Answers by the assistant',
  );
  return readDocument(env, owner, { app: '' }, doc.id).then((d) => ({ status: 'written', parts: (d.parts as unknown[]) ?? [] }));
}

/** Adds a reference to references.bib, with a cite key made from it unless given. */
export async function addReference(
  env: Env,
  owner: string,
  raw: unknown,
  ref: { key?: string; title: string; authors?: string; year?: string; venue?: string; url?: string },
) {
  const doc = await ownedDoc(env, owner, raw);
  let key = '';
  await changeFile(
    env, owner, doc, 'references.bib',
    (now) => {
      const taken = bibKeys(now);
      key = ref.key?.trim() || makeCiteKey({ title: ref.title, authors: ref.authors ?? null, year: ref.year ?? null }, taken);
      if (taken.includes(key)) throw new UserError(`The cite key ${key} is taken. Pick another.`, 409);
      return `${now.replace(/\s+$/, '')}${now.trim() ? '\n\n' : ''}${bibtexEntry({ key, title: ref.title, authors: ref.authors, year: ref.year, venue: ref.venue, url: ref.url })}\n`;
    },
    `Reference ${ref.title.slice(0, 60)}`,
  );
  return { status: 'added', key, cite_as: doc.engine === 'latex' ? `\\cite{${key}}` : `[@${key}]` };
}

const IMAGE_TYPES: Record<string, string> = { 'image/png': 'png', 'image/jpeg': 'jpg', 'image/gif': 'gif', 'image/webp': 'webp' };

/** Stores an image in the document under images/ and answers the line that shows it. */
export async function addImage(env: Env, owner: string, raw: unknown, bytes: Uint8Array, mime: string) {
  const doc = await ownedDoc(env, owner, raw);
  const extension = IMAGE_TYPES[mime.split(';')[0].trim().toLowerCase()];
  if (!extension) throw new BadRequest('Images are PNG, JPEG, GIF or WebP.');
  const entry = await bytesEntry(env, owner, bytes);
  const path = `images/image-${entry.sha256.slice(0, 8)}.${extension}`;
  await commitFiles(env, owner, doc.id, async (files) => (files[path] ? null : { ...files, [path]: entry }), `Image ${path}`);
  const write_as = doc.engine === 'latex' ? `\\includegraphics[width=\\linewidth]{${path}}` : doc.engine === 'typst' ? `#image("${path}")` : `![](${path})`;
  return { status: 'stored', path, write_as };
}

// ── Name, course, removal ─────────────────────────────────────────────────

export async function updateDocument(env: Env, owner: string, raw: unknown, input: { name?: string; course_id?: string | null }) {
  await ownedDoc(env, owner, raw);
  const body: Record<string, unknown> = {};
  if (input.name !== undefined) body.name = input.name;
  if (input.course_id !== undefined) body.course = input.course_id;
  return updatePaper(env, owner, raw, body);
}

export async function deleteDocument(env: Env, owner: string, raw: unknown) {
  await ownedDoc(env, owner, raw);
  await updatePaper(env, owner, raw, { deleted: true });
  return { status: 'removed' };
}

// ── History ───────────────────────────────────────────────────────────────

/** The latest revisions, or one with a file's text then (the entry file unless `file`). */
export async function history(env: Env, owner: string, raw: unknown, input: { revision?: number; file?: string }) {
  const doc = await ownedDoc(env, owner, raw);
  const list = await listRevisions(env, owner, doc.id, 50, null);
  if (input.revision === undefined) return { revisions: list };
  const found = list.find((r) => r.n === input.revision);
  if (!found) throw new NotFound(`Revision ${input.revision} is not among the latest 50.`);
  const rev = await readRevision(env, owner, doc.id, found.revision);
  const path = input.file || doc.main;
  const entry = rev.files?.[path];
  const bytes = entry ? await blobBytes(env, owner, entry.sha256) : null;
  return { ...rev, files: Object.keys(rev.files ?? {}), file: path, text: bytes ? utf8Text(bytes) : null };
}

/** Goes back to a revision: its texts written live (merging with what is typed now), then all of its files as a new revision. */
export async function restore(env: Env, owner: string, raw: unknown, n: number) {
  const doc = await ownedDoc(env, owner, raw);
  const list = await listRevisions(env, owner, doc.id, 50, null);
  const found = list.find((r) => r.n === n);
  if (!found) throw new NotFound(`Revision ${n} is not among the latest 50.`);
  const rev = await readRevision(env, owner, doc.id, found.revision);
  const back = rev.files ?? {};
  for (const [path, entry] of Object.entries(back)) {
    if (!isLivePath(path) || entry.size > MAX_LIVE_BYTES) continue;
    const bytes = await blobBytes(env, owner, entry.sha256);
    const text = bytes ? utf8Text(bytes) : null;
    const live = text === null ? null : await liveFile(env, owner, doc.id, path);
    if (live && text !== null) await writeLiveText(env, owner, live, () => text);
  }
  const made = await commitFiles(env, owner, doc.id, async () => back, `Back to revision ${n}`);
  return { status: made ? 'restored' : 'unchanged', revision: made ?? n };
}
