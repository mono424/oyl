import { LoroDoc } from 'loro-crdt/base64/index.js';
import type { Env } from './env';
import { Surreal, UserError, fromBase64, toBase64 } from './surreal';
import { blobBytes, commitRevision, type FileEntry, putBlob, readHead, utf8Text } from './sync';

/**
 * Writing a document's live text from the API (docs/documents.md): what
 * ChatGPT writes goes into the same Loro documents the web and the Mac edit,
 * so it shows in their editors as it lands and merges with what they type.
 *
 * A live file (`paper_file`) is a sp00ky CRDT field: its edits are rows of
 * `paper_file__crdt_log`, folded by the sync node into a published snapshot
 * (`_00_crdt_doc`) and the row's `content`. The API rebuilds the document
 * from both, adds the seed the way every client does (apps/web/src/lib/
 * paper-live.ts, crates/oyl-sync/src/live_text.rs; keep the three in step),
 * makes its change as a peer of its own and writes it as a log row. Clients
 * take a row only when its ops are all its `peer`'s, at most 256 KiB, so the
 * seed and the change go as separate rows.
 */

const FIELD = 'content';
/** The largest edit a log row may carry (the generated column's cap, and the clients'). */
const MAX_DELTA = 256 * 1024;

export interface LiveFileRow {
  id: string;
  path: string;
  /** SHA-256 of the seed's bytes. */
  seed: string;
}

const hex = (bytes: ArrayBuffer) => [...new Uint8Array(bytes)].map((b) => b.toString(16).padStart(2, '0')).join('');
const sha256 = (bytes: Uint8Array) => crypto.subtle.digest('SHA-256', bytes);
const encoder = new TextEncoder();

/**
 * The peer of a file's seed edit: the first 8 bytes of SHA-256("oyl-seed\n<file
 * id>\n<SHA-256 hex of the text>"), big-endian, below 2^53, never 0.
 */
export async function seedPeer(fileId: string, text: string): Promise<string> {
  const digest = new Uint8Array(await sha256(encoder.encode(`oyl-seed\n${fileId}\n${hex(await sha256(encoder.encode(text)))}`)));
  let peer = 0n;
  for (let i = 0; i < 8; i++) peer = (peer << 8n) | BigInt(digest[i]);
  peer &= (1n << 53n) - 1n;
  return String(peer === 0n ? 1n : peer);
}

/** A fresh peer for one write, below 2^53 like the clients' own. */
function randomPeer(): string {
  const words = new Uint32Array(2);
  crypto.getRandomValues(words);
  const id = (words[0] & 0x1fffff) * 4294967296 + words[1];
  return String(id === 0 ? 1 : id);
}

/** A live file's document as published and logged, with its seed; `seed` is set when the log lacks it. */
async function openDoc(env: Env, owner: string, file: LiveFileRow): Promise<{ doc: LoroDoc; seed: { peer: string; blob: Uint8Array } | null }> {
  const state = await Surreal.system(env).query<{ snapshot?: string | null; logs?: string[] | null }>(
    `RETURN {
       snapshot: (SELECT VALUE encoding::base64::encode(snapshot) FROM type::record('_00_crdt_doc', [type::record($doc), $field]) WHERE snapshot != NONE)[0],
       logs: (SELECT VALUE encoding::base64::encode(data) FROM paper_file__crdt_log WHERE doc = type::record($doc) AND field = $field ORDER BY created_at)
     }`,
    { doc: file.id, field: FIELD },
  );
  const doc = new LoroDoc();
  if (state?.snapshot) doc.import(fromBase64(state.snapshot));
  const logs = (state?.logs ?? []).map(fromBase64);
  if (logs.length) doc.importBatch(logs);

  const bytes = await blobBytes(env, owner, file.seed);
  const text = bytes ? utf8Text(bytes) : null;
  if (text === null) throw new UserError(`${file.path} is not text.`, 422);
  if (!text) return { doc, seed: null };
  const peer = await seedPeer(file.id, text);
  if (doc.oplogVersion().get(peer as `${number}`)) return { doc, seed: null };
  // Made exactly as the clients make it: in an empty document, so every
  // client's seed is the very same operation.
  const seeding = new LoroDoc();
  seeding.setPeerId(peer as `${number}`);
  seeding.getText(FIELD).insert(0, text);
  seeding.commit();
  const blob = seeding.export({ mode: 'update' });
  doc.import(blob);
  return { doc, seed: { peer, blob } };
}

/** A live file's text as everyone's edits make it now. */
export async function readLiveText(env: Env, owner: string, file: LiveFileRow): Promise<string> {
  return (await openDoc(env, owner, file)).doc.getText(FIELD).toString();
}

async function appendLog(env: Env, file: LiveFileRow, peer: string, blob: Uint8Array) {
  if (blob.byteLength > MAX_DELTA) throw new UserError(`This change to ${file.path} is too large at once. Make it in smaller steps.`, 413);
  await Surreal.system(env).query(
    `CREATE type::record('paper_file__crdt_log', $key) CONTENT {
       doc: type::record($doc), field: $field, peer: $peer, data: encoding::base64::decode($data)
     } RETURN NONE`,
    { key: `k${crypto.randomUUID().replaceAll('-', '')}`, doc: file.id, field: FIELD, peer, data: toBase64(blob) },
  );
}

/**
 * Changes a live file: `make` gets its text and answers the new one (or null
 * for no change). The change is the difference, so what others type meanwhile
 * stays. Answers the text before and after.
 */
export async function writeLiveText(
  env: Env,
  owner: string,
  file: LiveFileRow,
  make: (text: string) => string | null,
): Promise<{ before: string; after: string; changed: boolean }> {
  const { doc, seed } = await openDoc(env, owner, file);
  const text = doc.getText(FIELD);
  const before = text.toString();
  const next = make(before);
  if (next === null || next === before) return { before, after: before, changed: false };
  const from = doc.oplogVersion();
  const peer = randomPeer();
  doc.setPeerId(peer as `${number}`);
  text.update(next, { timeoutMs: 2000 });
  doc.commit();
  const blob = doc.export({ mode: 'update', from });
  if (seed) await appendLog(env, file, seed.peer, seed.blob);
  await appendLog(env, file, peer, blob);
  return { before, after: doc.getText(FIELD).toString(), changed: true };
}

/**
 * A revision by the assistant on the document's head with these texts (and
 * blobs) in place: the history of what it wrote, as the web keeps one of what
 * is typed there. Goes again on a head that moved meanwhile.
 */
export async function commitFiles(
  env: Env,
  owner: string,
  documentId: string,
  change: (files: Record<string, FileEntry>) => Promise<Record<string, FileEntry> | null>,
  message?: string,
): Promise<number | null> {
  for (let attempt = 0; attempt < 4; attempt++) {
    const head = await readHead(env, owner, documentId).catch(() => null);
    const files = await change({ ...(head?.files ?? {}) });
    if (!files) return null;
    try {
      const made = await commitRevision(env, { userId: owner, token: '' }, documentId, {
        parent: head?.revision ?? null,
        files,
        author: 'agent',
        ...(message ? { message } : {}),
      });
      return made.body.n;
    } catch (error) {
      if (error instanceof UserError && error.status === 409) continue;
      throw error;
    }
  }
  throw new UserError('The document keeps changing elsewhere. Try again in a moment.', 503);
}

/** Stores text as a blob and answers its entry for a revision's file map. */
export async function textEntry(env: Env, owner: string, text: string): Promise<FileEntry> {
  return bytesEntry(env, owner, encoder.encode(text));
}

/** Stores bytes as a blob and answers their entry for a revision's file map. */
export async function bytesEntry(env: Env, owner: string, bytes: Uint8Array): Promise<FileEntry> {
  const sha = hex(await sha256(bytes));
  await putBlob(env, owner, sha, new Blob([bytes]).stream(), bytes.byteLength);
  return { sha256: sha, size: bytes.byteLength };
}
