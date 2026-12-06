# Oyl sync protocol (v1)

Oyl is offline-first: a paper is a folder on the user's disk and the desktop
app works fully without a network. Sync copies papers to the user's Oyl Cloud
account so they are backed up, open on other machines and show up in the web
app. Writes (commits, blobs) go through a small HTTP API on the Oyl API Worker,
which checks every commit against the head and every blob against its hash.
Reads are live: the desktop app holds a **sp00ky** live query on the account's
`paper_sync` rows (the Rust client, `spooky-core`), like the web app, so it
hears of a new paper or a moved head at once instead of polling.

The server side is `apps/api/src/sync.ts` (papers, revisions, blobs) and
`apps/api/src/sync-device.ts` (sign-in), tested in `apps/api/test/sync.test.ts`.

## Model

- **Paper**: one synced paper folder, and on the web every kind of document
  (docs/documents.md). `paper_sync` record (the table is not called `paper`:
  that was a web document's bibliography entry): `id`, `owner`, `name`,
  `engine` (`typst` | `latex` | `markdown`), `main` (relative path of the
  entry file), `head` (the latest revision, NONE before the first commit),
  `updated_by` (the head's author), `created_at`, `updated_at`, `deleted_at`
  (set while soft-deleted). The API answers these as `created`, `updated` and
  `deleted` (a boolean). The web files it with `course`, shows it by `kind`
  (`document`, or `homework` beside its exercise sheet) and links the
  material it was started from as `source`; all three are optional, and the
  API answers `kind` as `document` when unset. A Markdown document's entry is
  `main.md`; the desktop app does not open those yet.
- **Blob**: a file's bytes, addressed by `sha256` (lowercase hex). Stored
  once per owner. Text and binary alike. Max 50 MiB (52,428,800 bytes) per blob.
- **Revision**: an immutable snapshot of a paper: `paper_revision` record
  with `id`, `paper`, `n` (1, 2, 3, ... per paper), `parent` (previous
  revision or none), `files` (map of relative path → `{ sha256, size }`),
  `file_count`, `size` (bytes of all files), `author` (`device:<name>` |
  `web` | `agent`), `message`, `created_at`. A revision lists every tracked
  file of the paper, so any revision can be materialised alone. In the
  database `files` is a JSON string with the paths sorted, marked `@opaque` so
  the sync node does not keep it in memory; the API answers it as an object.
- What is synced is what the desktop history tracks plus the assets a paper
  needs (figures, PDFs in `sources/`, `.bib`, styles). Never `.oyl/`, `.git/`,
  build output, or files over 50 MiB.

### Paths

A path in `files` (and `main`) is relative to the paper folder, uses `/`,
is Unicode NFC (normalize macOS file names before sending), at most 512
characters, with no empty, `.` or `..` segments, no backslash or control
characters, and does not start with `.oyl/` or `.git/`. Two paths of one
revision may not differ only in case (a macOS folder could not hold both).
The server refuses anything else with 400 and compares paths byte for byte.

### Where the bytes live

Blobs are files in the `materials` SurrealDB bucket
(`schema/buckets/materials.surql`), where uploaded PDFs, page images and
uploaded sites already live, so there is one storage system to deploy and back
up. Each blob has a server-only `sync_blob` row (owner, sha256, size, parts)
whose id is derived from the owner and the hash, so the same bytes are stored
once per owner and one owner's hash never reveals another's blob. The bytes are
split into parts of 1 MiB (SurrealDB's request size) at
`/papers/<blob key>_<n>`. An upload streams through the Worker: parts are
written to a staging path while the SHA-256 is computed, and only when it
matches the name are they moved into place and the row written. A wrong or
oversized upload leaves nothing behind. Blobs are never changed and, in v1,
never deleted (revisions are kept forever).

## Auth

`Authorization: Bearer <token>`: the same account tokens the web app uses
(`verifyUserToken`), or a sync key created for a device. The desktop signs in
with a device flow (in the style of RFC 8628):

1. `POST /api/sync/device { device_name }` → `{ device_code, user_code,
   verify_url, interval, expires_in }`. `device_name` is what the user will
   see ("MacBook Pro", at most 60 characters, default "Mac"). `user_code` is
   eight consonants shown as `BCDF-GHJK`; `interval` is 5 (seconds) and
   `expires_in` 600.
2. The app shows the code and opens `verify_url` (the web app's
   `/connect?code=<user_code>`), where the signed-in user checks the code and
   approves "Oyl on <device name>". The page also takes the code typed in
   (`/connect` alone).
3. The app polls `POST /api/sync/device/token { device_code }` every
   `interval` seconds:
   - `202 { status: "pending", interval }` (with `Retry-After`) while the user
     has not answered,
   - `429 { code: "slow_down", interval }` when it polls faster than
     `interval`; wait and poll again,
   - `403 { code: "access_denied" }` once the user declined,
   - `410 { code: "expired_token" }` for an unknown, expired or already used
     code: start again at step 1,
   - `200 { token, account: { id, name, email } }` once approved, exactly
     once. Approving gives the device another 10 minutes to collect it.

   The token is a sync key: `oyl_sync_` followed by 43 base64url characters.
   Store it in the macOS Keychain. It does not expire.

The key opens `/api/sync/*` and, for the live reads, a SurrealDB session: not
the MCP server and not the other API routes. On the server it is an `api_key`
row "Oyl on <device name>" (listed under Connections in Settings, where the
user revokes it) plus a server-only `sync_device` row with the key's SHA-256.
Revoking takes effect on the next request: every endpoint then answers `401`,
and the app should drop the key and offer to sign in again.

### The database session

The key signs in to SurrealDB through the `device` record access
(`schema/src/schema.surql`): `signin { ns, db, ac: "device", key }`. Its SIGNIN
accepts a key whose `sync_device` row has a connection that is not revoked,
and the session is the key's owner, so the tables' permissions apply as for
the web app (record users read their own papers and revisions and write
none). Sessions last a day; the app signs in again with the key well before
that and whenever the session is gone. A revoked key is refused at its next
sign-in ("No record was returned"); the app then asks the API, and a `401`
there signs it out.

## Endpoints (all JSON unless noted, all under `/api/sync`)

Base URL: the deployed app's origin, `https://talktobolo.stg.spky.cloud` today
(`http://localhost:8787` for the local stack, `pnpm dev`). Make it a setting.

Errors are `{ error: "<message for people>" }` plus the fields noted. Record
ids are strings like `paper_sync:k3f...` and `paper_revision:k9a...`; in a
path, percent-encode them (`paper_sync%3Ak3f...`) or send only the key after
the colon.

| Method & path | Does |
| --- | --- |
| `GET /database` | Where the live reads go: `{ endpoint, namespace, database }`, `endpoint` the SurrealDB RPC socket (`wss://host/rpc`). The Worker's own database address unless `DB_PUBLIC_URL` is set. Keep the answer for offline starts |
| `GET /papers` | List the caller's papers, removed ones included: `[{ id, name, engine, main, head, updated_by, created, updated, deleted }]`, latest change first |
| `POST /papers` | Create `{ name, engine, main, id?, kind?, course?, source?, files? }` → `201` with the paper (as in the list). `id` is optional: one the client makes up (`paper_sync:k` + 32 lowercase hex digits) makes a retry safe, answering `200` with the paper already made (`409` if another account has it). `files` (`{ path: text }`, the entry among them, at most 16 files of 512 KiB) become the first revision, by `web` or the device, and their live text, in the same request |
| `PATCH /papers/:id` | Any of `{ name, main, engine, deleted, course }` → the paper. `deleted: true` soft-deletes, `false` restores; `course` files it under one of the account's courses, `null` takes it out |
| `GET /papers/:id/head` | `{ revision, n, parent, files, author, message, created, file_count, size }` (404 when empty) |
| `GET /papers/:id/revisions?limit=&before=` | Recent revisions, newest first (no file maps): `[{ revision, n, parent, author, message, created, file_count, size }]`. `limit` 1 to 200 (default 50), `before=<n>` pages back |
| `GET /papers/:id/revisions/:rev` | One revision with its file map, as `head` |
| `POST /blobs/missing` | `{ hashes: [...] }` (at most 1000) → `{ missing: [...] }` - which the server lacks, in the order asked |
| `PUT /blobs/:sha256` | Upload bytes (`application/octet-stream`); the server checks the hash. `201 { sha256, size }`, or `200` when it had them already (the body is not read). `400 { sha256 }` with the actual hash on a mismatch, `413` over 50 MiB |
| `GET /blobs/:sha256` | Download bytes (`ETag` = `"<sha256>"`, `Cache-Control: private, max-age=31536000, immutable`, `If-None-Match` → `304`) |
| `POST /papers/:id/revisions` | Commit `{ parent, files, message?, author? }` → `201 { revision, n }`; `409 { head }` when `parent` is not the current head (compare-and-set) |
| `POST /papers/:id/files` | Makes the live text rows (`paper_file`) for the head's text files that have none and answers all of them: `[{ id, path, seed }]` (see Live text). A commit that makes a revision does this too |

All blobs a revision references must exist before it is committed (`422
{ missing: [...] }` lists the missing ones), and each file's `size` must be
its blob's. Commits are atomic: either the revision becomes head or nothing
changes.

Commit details:

- `parent` is the revision the commit was made on, `null` for the first.
- `files` is the whole file map (at most 5000 files). `message` is optional
  (at most 2000 characters). `author` defaults to `device:<the key's device
  name>`, or `web` for the web app's session.
- `409 { head }`: `head` is the current head as `GET /head` returns it,
  file map included (`null` if the paper has none), so a pull can start from
  it without another request.
- `200 { revision, n, unchanged: true }`: nothing new was made, because
  `files` equal the head's, or because the head is this very commit (made on
  `parent` with these files): a retry after a lost response is safe.
- `410` when the paper is soft-deleted: restore it (`PATCH deleted: false`)
  or stop syncing it.

Limits: blob 50 MiB, 1000 hashes per `blobs/missing`, 5000 files and a 4 MB
JSON body per commit, 200 revisions per page, names 200 characters, paths 512.
Every request is cheap to retry: blob uploads are idempotent by hash, commits
by the rules above. Back off on `429` and `5xx` (honour `Retry-After`).

The web app's `/connect` page also uses `POST /device/request { user_code }`
and `POST /device/approve { user_code, allow }`, with the user's session only.

## Desktop algorithm

State per paper in `<paper>/.oyl/sync.json`: `{ paper_id, synced_revision,
synced_files }`, the last revision both sides agree on (the merge base).

- **Push** (local changed since `synced_files`, 5 s after the last save but
  at most 30 s after the first one not yet pushed, and on demand; text files
  travel live meanwhile, see Live text): hash changed files → `blobs/missing` → upload missing
  → commit with `parent = synced_revision`. `201` (or `200 unchanged`) →
  record it. `409` → pull first (from the `head` in the answer), then push
  again.
- **Pull** (on open, when the live `paper_sync` row's `head` is not
  `synced_revision`, after a 409, and every 10 minutes as a safety net; every
  30 s when the cloud offers no database): read head over the API; if it
  differs from `synced_revision`, download missing blobs into a private
  working copy and treat the remote revision like an agent branch: files the
  user did not change since `synced_files` are applied directly; files both
  sides changed are merged three-way (base = `synced_files`) with the same
  engine as agent branches; real conflicts go to the same review UI. Then
  record the remote revision as synced (and push the merge result if any).
- **Offline**: everything keeps working; a status dot says "Offline: will
  sync". Retries back off (5 s → 5 min). A `401` means signed out: stop and
  offer to sign in again.
- **First sync** of an existing local paper creates the cloud paper and
  pushes; opening a cloud paper on a new machine downloads its head into a
  chosen folder.

## Web app

The web app lists synced papers under **Papers** in the sidebar (name, engine,
last change and the device it came from) and approves devices on `/connect`.
A paper opens in the LaTeX editor's layout: a file of it in the editor (the
entry file unless `?file=` picks another), and beside it the rendered paper
(LaTeX, with its `\input`s put in place and its `.bib` cited), its files and
its revisions. It reads `paper_sync`, `paper_revision` and `paper_file` live
through sp00ky and the bytes through `GET /blobs/:sha256`. Text files are
written live (below); a revision picked in the history shows in place of the
editor, as source or as what it changed, and **Restore** puts its text into
the live documents and commits its files as a new revision.

## Live text

The text files of a paper (`.tex .ltx .sty .cls .bib .bst .bbx .cbx .dtx .typ
.md .markdown .txt`, up to 512 KiB) are written live by the web app and every
Mac at once, merged keystroke by keystroke, through sp00ky's CRDT fields
(Loro; `docs/crdt-v2.md` in sp00ky):

- Each is a `paper_file` row (`owner`, `paper`, `path`, `seed`, `content`),
  `content` annotated `-- @crdt text`. Edits travel as rows of the generated
  `paper_file__crdt_log`, each holding Loro ops of one peer its author claimed
  in `_00_crdt_peer`; every client imports every row that passes sp00ky's
  acceptance rule, and the sync node folds the log into `content` and a
  published snapshot (`_00_crdt_doc`).
- Only the API makes the rows: `POST /papers/:id/files` (answers
  `[{ id, path, seed }]`) makes one for each live file of the head that has
  none, and every commit that makes a revision does the same. The id is
  `paper_file:f` + the first 32 hex digits of SHA-256("<paper id>\n<path>");
  `seed` is the blob of the text the file had then.
- Every client adds the seed to the document as the same edit: the seed text
  (its bytes as UTF-8, a byte order mark kept) inserted into an empty document
  by the peer made of the first 8 bytes of SHA-256("oyl-seed\n<file id>\n<SHA-256
  hex of the text>"), big-endian, below 2^53, never 0. Identical ops under one
  id land once, however many clients add them.
- The web app binds the editor to the field's document (`openCrdtField`,
  `apps/web/src/lib/paper-live.ts`). It also commits what was typed there as a
  revision (author `web`) once typing pauses for 15 s, and when the page is
  left, so the history has it without a Mac.
- The desktop (`crates/oyl-sync/src/live_text.rs`) speaks the same protocol in
  Rust (spooky-core has no CRDT fields): log rows through a live query, its
  own rows written straight to the database (spooky-core's outbox does not
  keep bytes), the published snapshot read on a cold start. Files stay the
  truth on disk: a change of a file goes into its document as the edits it
  makes, merged character by character with what arrived meanwhile, and a
  change of the document from elsewhere is written to the file and the open
  editor takes it in. Without kept state a file joins only once the server's
  snapshot and log are in, from the text of `synced_files` as the base.
  Documents are kept in `<paper>/.oyl/live/`.
- Revisions stay the history and the home of every other file. A pull leaves
  a live file that is on disk alone (its document already holds both sides);
  a push still sends it as it is on disk. A file removed elsewhere is removed
  by the pull; a new one arrives by it and is live from then on.

## Live reads (sp00ky)

`paper_sync` and `paper_revision` are ordinary SurrealDB tables with
per-owner permissions (record users read their own rows and write none), so
both clients read them through sp00ky. The desktop app
(`crates/oyl-sync/src/live.rs`) keeps a replica of the account's rows in the
app's data folder (`cloud/<hash of cloud and account>/`), so the library lists
cloud papers offline too, and feeds each open paper's sync loop the head the
live row reports. The pull itself, the merge and the review are unchanged:
the live row only says when to pull, and the pull reads the head over the API,
so a row that lags behind a commit this Mac just made costs one request and
never a wrong merge. Blobs stay content-addressed over the API.

`crates/oyl-sync/tests/live.rs` runs this against a local stack with the
schema and migrations (`spky dev --apply-migrations` on a project holding
`schema/`), with `OYL_LIVE_ENDPOINT=ws://127.0.0.1:8666/rpc`.
