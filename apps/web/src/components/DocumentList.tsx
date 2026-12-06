import { A, useNavigate } from '@solidjs/router';
import { type Component, createMemo, createSignal, For, type JSX, Show } from 'solid-js';
import { useDb, useQuery } from '@spooky-sync/client-solid';
import { FileCode2, type LucideProps, NotebookPen, PenLine, Plus } from 'lucide-solid';
import type { schema } from '../schema.gen';
import { updateDocument } from '../lib/api';
import { useAuth } from '../lib/auth';
import { authorLabel } from '../lib/cloud-papers';
import { ENGINE_LABEL, type Engine, newDocument } from '../lib/docs';
import { idKey } from '../lib/ids';
import { kindColor } from '../lib/palette';
import { qCourses, qDocuments } from '../lib/query';
import { ago, pillClass } from './page';
import { Loader } from './ui';

type DocumentRow = { id: string; name: string; engine: string; kind?: string | null; course?: string | null; updated_at?: unknown; updated_by?: string | null };

/** How a document shows in lists: its mark, color and kind. */
export function documentLook(doc: { engine: string; kind?: string | null }): { icon: Component<LucideProps>; color: string; label: string } {
  if (doc.kind === 'homework') return { icon: NotebookPen, color: kindColor('homework'), label: 'Homework' };
  if (doc.engine === 'markdown') return { icon: PenLine, color: kindColor('document'), label: 'Markdown' };
  return { icon: FileCode2, color: kindColor(doc.engine === 'latex' ? 'tex' : 'paper'), label: ENGINE_LABEL[doc.engine as Engine] ?? doc.engine };
}

export const documentPath = (id: string) => `/documents/${idKey(id)}`;

/** "+ New" with the three formats; the new document opens. */
export function NewDocumentButton(props: { course?: string | null; quiet?: boolean; label?: string }) {
  const db = useDb<typeof schema>();
  const navigate = useNavigate();
  const [open, setOpen] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const [error, setError] = createSignal<string | null>(null);
  const make = async (engine: Engine) => {
    setOpen(false);
    setBusy(true);
    setError(null);
    try {
      navigate(`/documents/${await newDocument(db, { engine, course: props.course ?? null })}`);
    } catch (err) {
      setError(err instanceof Error ? err.message : 'The document could not be made.');
    } finally {
      setBusy(false);
    }
  };
  const item = 'flex h-11 w-full items-center gap-2.5 rounded-lg px-3 text-left text-[15px] hover:bg-soft md:h-10';
  return (
    <div class="relative">
      <button type="button" class={pillClass(props.quiet)} disabled={busy()} aria-haspopup="menu" aria-expanded={open()} onClick={() => setOpen(!open())}>
        <Show when={busy()} fallback={<Plus size={17} stroke-width={1.75} />}>
          <Loader size={4} label="Making the document" />
        </Show>
        <span class="max-sm:hidden">{props.label ?? 'New'}</span>
      </button>
      <Show when={open()}>
        <div class="fixed inset-0 z-40" onClick={() => setOpen(false)} />
        <div role="menu" class="absolute right-0 z-50 mt-2 w-64 rounded-xl border border-line bg-raised p-1.5 shadow-raised" onKeyDown={(e) => e.key === 'Escape' && setOpen(false)}>
          <For each={(['markdown', 'latex', 'typst'] as const).map((engine) => ({ engine, look: documentLook({ engine }) }))}>
            {({ engine, look }) => (
              <button type="button" role="menuitem" class={item} onClick={() => void make(engine)}>
                <look.icon size={17} stroke-width={1.7} style={{ color: look.color }} />
                <span class="min-w-0 flex-1">{engine === 'markdown' ? 'Notes' : `${look.label} document`}</span>
                <span class="text-[12px] text-faint">{look.label}</span>
              </button>
            )}
          </For>
        </div>
      </Show>
      <Show when={error()}>
        <p role="alert" class="absolute right-0 top-full z-10 mt-2 w-64 rounded-xl bg-danger-soft px-3 py-2 text-[13px] text-danger">{error()}</p>
      </Show>
    </div>
  );
}

/**
 * Documents as rows: a course's, or (`course` left out) all of them grouped
 * by course, the ones in no course first. A row can be moved to another
 * course.
 */
export function DocumentList(props: { course?: string; empty?: JSX.Element }) {
  const db = useDb<typeof schema>();
  const auth = useAuth();
  const docs = useQuery(() => (auth.userId() ? qDocuments(db, auth.userId()!) : null));
  const courses = useQuery(() => (auth.userId() ? qCourses(db, auth.userId()!) : null));
  const shown = createMemo(() =>
    ((docs.data() ?? []) as DocumentRow[]).filter((d) => !(d as { deleted_at?: unknown }).deleted_at && (props.course === undefined || d.course === props.course)),
  );
  const groups = createMemo(() => {
    if (props.course !== undefined) return [{ id: props.course, title: null as string | null, rows: shown() }];
    const known = new Set((courses.data() ?? []).map((c) => c.id as string));
    const unfiled = shown().filter((d) => !d.course || !known.has(d.course));
    return [
      ...(unfiled.length ? [{ id: '', title: 'Not in a course', rows: unfiled }] : []),
      ...(courses.data() ?? []).map((c) => ({ id: c.id as string, title: c.title, rows: shown().filter((d) => d.course === c.id) })).filter((g) => g.rows.length),
    ];
  });
  const move = (doc: DocumentRow, course: string) => void updateDocument(db, doc.id, { course: course || null }).catch(() => undefined);

  return (
    <Show
      when={shown().length}
      fallback={
        <Show when={!docs.isLoading()} fallback={<Loader size={6} label="Loading documents" class="mx-auto my-10 text-faint" />}>
          {props.empty}
        </Show>
      }
    >
      <div class="space-y-8">
        <For each={groups()}>
          {(group) => (
            <section aria-label={group.title ?? 'Documents'}>
              <Show when={group.title}>
                <h2 class="mb-2 text-[15px] font-medium text-muted">{group.title}</h2>
              </Show>
              <ul class="-mx-3">
                <For each={group.rows}>
                  {(doc) => {
                    const look = documentLook(doc);
                    return (
                      <li class="group flex items-center gap-1 rounded-xl pr-1 transition-colors hover:bg-soft">
                        <A href={documentPath(doc.id)} class="flex min-w-0 flex-1 items-center gap-3 px-3 py-2.5">
                          <look.icon size={19} stroke-width={1.6} class="shrink-0" style={{ color: look.color }} />
                          <span class="min-w-0 flex-1">
                            <span class="block truncate text-[15px]">{doc.name}</span>
                            <span class="block truncate text-[13px] text-muted">
                              {look.label}
                              <Show when={doc.updated_by?.startsWith('device:')}> · from {authorLabel(doc.updated_by)}</Show>
                            </span>
                          </span>
                          <span class="shrink-0 text-[13px] text-faint">{ago(doc.updated_at)}</span>
                        </A>
                        <label class="relative shrink-0 sm:opacity-0 sm:group-hover:opacity-100 sm:focus-within:opacity-100" title="Move to a course">
                          <span class="sr-only">Course of {doc.name}</span>
                          <select
                            class="h-9 max-w-36 cursor-pointer rounded-lg bg-transparent px-2 text-[13px] text-muted outline-none hover:bg-hover"
                            value={doc.course ?? ''}
                            onChange={(e) => move(doc, e.currentTarget.value)}
                          >
                            <option value="">No course</option>
                            <For each={courses.data() ?? []}>{(c) => <option value={c.id as string}>{c.title}</option>}</For>
                          </select>
                        </label>
                      </li>
                    );
                  }}
                </For>
              </ul>
            </section>
          )}
        </For>
      </div>
    </Show>
  );
}
