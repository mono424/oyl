import { bibtexEntry, makeCiteKey } from '../../../shared/references';
import type { Env } from './env';
import { bytesEntry, textEntry } from './live-text';
import { Surreal, fromBase64 } from './surreal';
import { commitRevision, createPaper, ensureLiveFiles, type FileEntry } from './sync';

/**
 * Moves the writing of before documents were one thing (docs/documents.md)
 * into documents, a few rows a run: each `document` with its papers (into
 * references.bib) and images, each `homework` with its answers (one Markdown
 * text, a marker line opening each part, `parts.json` for what the sheet says
 * about them) and images. The old row goes once its document is made, its
 * events taking what hung off it. A document's id comes from the old row's,
 * so a run cut short is taken up again where it stopped.
 */

const IMAGE_REF = /answer-image:([A-Za-z0-9_-]+)/g;
const EXTENSION: Record<string, string> = { 'image/png': 'png', 'image/jpeg': 'jpg', 'image/gif': 'gif', 'image/webp': 'webp' };

const hex = (bytes: ArrayBuffer) => [...new Uint8Array(bytes)].map((b) => b.toString(16).padStart(2, '0')).join('');
/** The document's id, the same for the same old row. */
const documentId = async (oldId: string) => `paper_sync:k${hex(await crypto.subtle.digest('SHA-256', new TextEncoder().encode(`oyl-moved\n${oldId}`))).slice(0, 32)}`;

/** Pasted images (`answer-image:<id>`) as files of the document; the text then points at them. */
async function moveImages(env: Env, owner: string, texts: string[]): Promise<{ files: Record<string, FileEntry>; rewrite: (text: string) => string }> {
  const ids = [...new Set(texts.flatMap((t) => [...t.matchAll(IMAGE_REF)].map((m) => m[1])))];
  const files: Record<string, FileEntry> = {};
  const paths = new Map<string, string>();
  for (const key of ids) {
    const image = await Surreal.system(env).query<{ b64: string; mime: string } | null>(
      `LET $row = SELECT mime FROM ONLY type::record('answer_image', $key) WHERE owner = type::record($owner);
       LET $bytes = IF $row { type::file('materials', '/answers/' + $key).get() } ELSE { NONE };
       RETURN IF $row AND $bytes { { mime: $row.mime, b64: encoding::base64::encode($bytes) } } ELSE { NONE };`,
      { key, owner },
    );
    if (!image) continue;
    const path = `images/${key}.${EXTENSION[image.mime] ?? 'jpg'}`;
    files[path] = await bytesEntry(env, owner, fromBase64(image.b64));
    paths.set(key, path);
  }
  return { files, rewrite: (text) => text.replace(IMAGE_REF, (m, key: string) => paths.get(key) ?? m) };
}

/** Makes the document with these files as its first revision, unless a run before made it already. */
async function make(
  env: Env,
  oldId: string,
  owner: string,
  paper: { name: string; engine: 'markdown' | 'latex'; main: string; kind?: 'homework'; course: string; source?: string | null },
  texts: Record<string, string>,
  binary: Record<string, FileEntry>,
) {
  const id = await documentId(oldId);
  const made = await createPaper(env, { userId: owner, token: '' }, { id, ...paper, source: paper.source ?? null });
  if (made.paper.head) return;
  const files: Record<string, FileEntry> = { ...binary };
  for (const [path, text] of Object.entries(texts)) files[path] = await textEntry(env, owner, text);
  await commitRevision(env, { userId: owner, token: '' }, id, { parent: null, files, author: 'web', message: 'Moved into documents' });
  await ensureLiveFiles(env, owner, id);
}

interface OldDocument {
  id: string;
  owner: string;
  course: string;
  title: string;
  source?: string | null;
  format?: string | null;
  content?: string | null;
}
interface OldPaper {
  id: string;
  cite_key?: string | null;
  title: string;
  authors?: string | null;
  year?: string | null;
  venue?: string | null;
  url?: string | null;
}
interface OldHomework {
  id: string;
  owner: string;
  course: string;
  title: string;
  sheet?: string | null;
}
interface OldAnswer {
  key: string;
  question: string;
  question_title?: string | null;
  label: string;
  points?: number | null;
  page?: number | null;
  prompt?: string | null;
  context?: string | null;
  anchor?: string | null;
  anchor_page?: number | null;
  content?: string | null;
}

async function moveDocument(env: Env, d: OldDocument) {
  const db = Surreal.system(env);
  const papers = (await db.query<OldPaper[]>('SELECT * FROM paper WHERE document = type::record($id) ORDER BY created_at, id', { id: d.id })) ?? [];
  const keys: string[] = [];
  const bib = papers.map((p) => {
    // Papers from before cite keys were cited by their record key.
    const key = p.cite_key?.trim() || p.id.slice(p.id.indexOf(':') + 1) || makeCiteKey(p, keys);
    keys.push(key);
    return bibtexEntry({ key, title: p.title, authors: p.authors, year: p.year, venue: p.venue, url: p.url });
  });
  const tex = d.format === 'tex';
  const images = await moveImages(env, d.owner, [d.content ?? '']);
  const main = tex ? 'main.tex' : 'main.md';
  await make(
    env, d.id, d.owner,
    { name: d.title, engine: tex ? 'latex' : 'markdown', main, course: d.course, source: d.source },
    { [main]: images.rewrite(d.content ?? ''), ...(bib.length || tex ? { 'references.bib': bib.length ? `${bib.join('\n\n')}\n` : '' } : {}) },
    images.files,
  );
  await db.query('DELETE type::record($id)', { id: d.id });
}

async function moveHomework(env: Env, h: OldHomework) {
  const db = Surreal.system(env);
  const answers = (await db.query<OldAnswer[]>('SELECT * FROM answer WHERE homework = type::record($id) ORDER BY position, id', { id: h.id })) ?? [];
  const images = await moveImages(env, h.owner, answers.map((a) => a.content ?? ''));
  const main = answers.map((a) => `<!-- part ${a.key} -->\n\n${images.rewrite(a.content ?? '').trim()}\n\n`).join('');
  const parts = answers.map((a) => ({
    key: a.key,
    question: a.question,
    questionTitle: a.question_title ?? null,
    label: a.label,
    points: a.points ?? null,
    page: a.page ?? null,
    prompt: a.prompt ?? '',
    context: a.context ?? null,
    anchor: a.anchor ?? '',
    anchorPage: a.anchor_page ?? null,
  }));
  await make(
    env, h.id, h.owner,
    { name: h.title, engine: 'markdown', main: 'main.md', kind: 'homework', course: h.course, source: h.sheet },
    { 'main.md': main, 'parts.json': `${JSON.stringify(parts, null, 2)}\n` },
    images.files,
  );
  await db.query('DELETE type::record($id)', { id: h.id });
}

/** Moves up to `limit` old documents and homework. Answers how many moved and how many are left. */
export async function migrateDocuments(env: Env, limit = 10) {
  const db = Surreal.system(env);
  const docs = (await db.query<OldDocument[]>('SELECT * FROM document ORDER BY created_at LIMIT $limit', { limit })) ?? [];
  let moved = 0;
  const failed: string[] = [];
  for (const d of docs) {
    try {
      await moveDocument(env, d);
      moved++;
    } catch (error) {
      console.error('[migrate] document', d.id, error);
      failed.push(d.id);
    }
  }
  const left = Math.max(0, limit - docs.length);
  const homework = left ? ((await db.query<OldHomework[]>('SELECT * FROM homework ORDER BY created_at LIMIT $limit', { limit: left })) ?? []) : [];
  for (const h of homework) {
    try {
      await moveHomework(env, h);
      moved++;
    } catch (error) {
      console.error('[migrate] homework', h.id, error);
      failed.push(h.id);
    }
  }
  const remaining = await db.query<number>('RETURN count(SELECT id FROM document) + count(SELECT id FROM homework)');
  return { moved, failed, remaining };
}
