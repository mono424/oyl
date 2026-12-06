# One document, many views

Oyl Cloud had grown five ways to write: documents (Markdown or LaTeX rows
with an event-written version history), homework (one `answer` row per part
of an exercise sheet), synced papers from the Mac (files, revisions and live
CRDT text), a document's bibliography rows, and "write notes" material. Each
saved differently and had its own editor, history and list.

They become one thing: a **document**. Lecture material stays what you read;
documents are what you write.

## The model

A document is today's synced paper (docs/sync-protocol.md): a folder of
files with revisions as history, blobs for the bytes, and live text files
(`paper_file`, `-- @crdt text`) that the web, the Mac and ChatGPT edit
together. The physical tables keep their names (`paper_sync`,
`paper_revision`, `paper_file`), because shipped Mac builds hard-code them;
the code and the UI call them documents.

`paper_sync` fields beyond the sync protocol's:

| Field | Meaning |
| --- | --- |
| `engine` | `markdown`, `latex` or `typst`: the format, and so the editor and preview |
| `kind` | `document` (default) or `homework`: the view |
| `course` | the course it is filed under (NONE: unfiled) |
| `source` | the material it was started from; for homework, the exercise sheet |

Files by format:

| Format | Entry | Other files |
| --- | --- | --- |
| Markdown | `main.md` | `references.bib`, `images/*` |
| LaTeX | `main.tex` | `references.bib`, `images/*`, any `\input` files |
| Typst | `main.typ` | whatever the Mac syncs |

Homework is a Markdown document whose `main.md` holds every answer, each part
opened by a marker line `<!-- part 1.b.ii -->` (the part's key on the sheet),
and whose `parts.json` holds what the sheet says about each part (label,
question, prompt, context, points, page, anchor). The homework view shows the
part under the cursor beside its excerpt of the sheet.

## Views

- **Markdown**: the live editor, rendered as you type (math, TikZ, tables,
  `[@key]` citations from `references.bib`).
- **LaTeX / Typst**: the source editor, the preview (LaTeX only, as before:
  LaTeX to Markdown, not a TeX compile), the files.
- **Homework**: the Markdown editor with the sheet beside it.

Every view shares one live editor (CodeMirror bound to the file's Loro text),
one history (revisions), one way to add images (files in the document), one
bibliography (`references.bib`) and one export.

## What goes

- Tables `document`, `paper`, `document_version`, `document_delta`,
  `homework`, `answer`, `answer_image`, once their rows are moved.
- Web: `routes/Document.tsx`, `routes/Homework.tsx`, `routes/CloudPapers.tsx`,
  `routes/Sessions.tsx`, `routes/Graph.tsx`, `components/Editor.tsx` (its
  part logic), `TexDocumentEditor.tsx`, `TexEditor.tsx`, `Versions.tsx`'s list,
  `Papers.tsx`, `SideTabs.tsx`, `CourseSearch.tsx`, `lib/drafts.ts`,
  `lib/homework.ts`, the course tabs Homework and Papers, "Write notes".
- API: the knowledge graph and course search routes (ChatGPT's understanding
  model and `search_course` stay), `documents.ts`, `homework.ts`,
  `answers.ts` once the MCP tools work on documents.

## Phases

1. [x] Remove the knowledge graph page and course search.
2. [x] Schema and API: `kind`, `source`, engine `markdown`; create documents
   from the web with their first files.
3. [x] Web: one Documents list per course, one document page with the three
   views on one live editor.
4. [~] Move existing documents and homework into documents: the
   `documents-migrate` schedule does it (apps/api/src/migrate-documents.ts),
   and the old routes, editors and API modules are gone. Left: once staging has
   none left, a migration that drops `document`, `paper`, `document_version`,
   `document_delta`, `homework`, `answer`, `answer_image` with their events
   (and `document_stale_save` in server-schema.surql), and the schedule.
5. [x] ChatGPT: MCP tools on documents (apps/api/src/writing.ts): read,
   create, write and edit live text through Loro (live-text.ts), homework
   answers by part, references, images, history and restore.
6. [ ] Mac: Markdown documents and homework open in the Mac app (Engine
   `markdown`, `main.md` projects). Until then a Markdown document shows on
   the Mac as a cloud paper it cannot open.
7. [ ] Clean up Home and the sidebar around documents.
