import { A, useNavigate, useParams, useSearchParams } from '@solidjs/router';
import { createEffect, createMemo, createSignal, For, type JSX, Match, onCleanup, Show, Switch } from 'solid-js';
import { type GetTable, type TableModel, useDb, useQuery } from '@spooky-sync/client-solid';
import { ArrowDownUp, Ellipsis, FileCode2, FileText, FileType2, Folder, FolderUp, Globe, Plus, Radar, Trash2, Upload } from 'lucide-solid';
import type { schema } from '../schema.gen';
import { useAuth } from '../lib/auth';
import { addPdfMaterial } from '../lib/materials';
import { type Engine, newDocument } from '../lib/docs';
import { reindexMaterial } from '../lib/jobs';
import { idKey, newId, whenSynced } from '../lib/ids';
import { COURSE_COLORS, courseColor, kindColor, LANGUAGES, type CourseColor } from '../lib/palette';
import { modeLabel, viaLabel } from '../lib/modes';
import { qCourseCalls, qDocuments, qMaterials, qMaterialsPage, qSiteList, useCourse } from '../lib/query';
import { type SiteBundle, siteFromDrop, siteFromFiles, uploadSite } from '../lib/sites';
import { Button, buttonClass, Field, formatDate, IconButton, inputClass, PageLoader, StatusText } from '../components/ui';
import { type ListWindow, scrollParent, VirtualList } from '../components/VirtualList';
import { Sheet } from '../components/Sheet';
import { HeaderEndActions, HeaderTitle } from '../components/HeaderSlot';
import { AddSourceSheet, SourceSheet, SourcesSection } from '../components/Sources';
import { callCard, documentCard, materialCard, modeIcon, pickCards } from '../components/cards';
import { DocumentList, documentLook, documentPath, NewDocumentButton } from '../components/DocumentList';
import { CardBand } from '../components/CardBand';
import { EditableTitle } from '../components/EditableTitle';
import { ago, IconTile, ListRow, ListSection, PageHero, PillTabs, pillClass } from '../components/page';

/** The course page's tabs, kept in the address (`?tab=`) so Back returns to the same one. */
const TABS = [
  { value: 'overview', label: 'Overview' },
  { value: 'material', label: 'Material' },
  { value: 'documents', label: 'Documents' },
  { value: 'sessions', label: 'Sessions' },
  { value: 'sites', label: 'Sites' },
  { value: 'sources', label: 'Sources' },
] as const;
type Tab = (typeof TABS)[number]['value'];
/** The tabs listed in an order the student picks. */
type SortedTab = 'material' | 'sites';
const isSorted = (t: Tab): t is SortedTab => t === 'material' || t === 'sites';

/** By date added, or by name. */
type Sort = 'newest' | 'oldest' | 'name';
const SORTS: { value: Sort; label: string }[] = [
  { value: 'newest', label: 'Newest first' },
  { value: 'oldest', label: 'Oldest first' },
  { value: 'name', label: 'Name' },
];
const SORT_KEY = 'course-list-sort';
const DEFAULT_SORTS: Record<SortedTab, Sort> = { material: 'oldest', sites: 'newest' };

/** Each tab's order, as the student last picked it on this device. */
function loadSorts(): Record<SortedTab, Sort> {
  const sorts = { ...DEFAULT_SORTS };
  try {
    const saved = JSON.parse(localStorage.getItem(SORT_KEY) ?? 'null') as Partial<Record<SortedTab, unknown>> | null;
    for (const tab of Object.keys(sorts) as SortedTab[]) {
      const v = saved?.[tab];
      if (SORTS.some((s) => s.value === v)) sorts[tab] = v as Sort;
    }
  } catch {
    // An unreadable value keeps the defaults.
  }
  return sorts;
}

/** Names in reading order: "Lecture 2" before "Lecture 10", capitals aside. */
const names = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });
const timeOf = (v: unknown) => (v instanceof Date ? v : new Date(String(v))).getTime() || 0;

function sortRows<T extends { id: unknown; title: string; created_at: unknown }>(rows: readonly T[], sort: Sort): T[] {
  const tie = (a: T, b: T) => String(a.id).localeCompare(String(b.id));
  return [...rows].sort((a, b) => {
    if (sort === 'name') return names.compare(a.title, b.title) || tie(a, b);
    const d = timeOf(a.created_at) - timeOf(b.created_at);
    return (sort === 'newest' ? -d : d) || tie(a, b);
  });
}

export default function CoursePage() {
  const params = useParams();
  const db = useDb<typeof schema>();
  const auth = useAuth();
  const navigate = useNavigate();
  const courseId = () => `course:${params.courseKey}`;

  const course = useCourse(db, auth.userId, courseId);

  const [search, setSearch] = useSearchParams();
  const tab = (): Tab => {
    const v = Array.isArray(search.tab) ? search.tab[0] : search.tab;
    return TABS.find((t) => t.value === v)?.value ?? 'overview';
  };
  const showTab = (t: Tab) => setSearch({ tab: t === 'overview' ? undefined : t }, { replace: true });

  const [sorts, setSorts] = createSignal(loadSorts());
  const setSort = (t: SortedTab, sort: Sort) => {
    setSorts({ ...sorts(), [t]: sort });
    localStorage.setItem(SORT_KEY, JSON.stringify(sorts()));
  };

  const [addingSource, setAddingSource] = createSignal(false);
  const [openSource, setOpenSource] = createSignal<FetcherRow | null>(null);
  const [dragging, setDragging] = createSignal(false);
  const [notice, setNotice] = createSignal<string | null>(null);
  const [siteProgress, setSiteProgress] = createSignal<string | null>(null);
  const [siteNotice, setSiteNotice] = createSignal<string | null>(null);

  // ── Header: the course's icon and name start the page's bar, its actions
  // end it. On the lists the search sticks under the bar.

  const [page, setPage] = createSignal<HTMLElement>();
  const [scrolled, setScrolled] = createSignal(false);

  createEffect(() => {
    const el = page() && scrollParent(page()!);
    if (!el) return;
    const onScroll = () => setScrolled(el.scrollTop > 0);
    onScroll();
    el.addEventListener('scroll', onScroll, { passive: true });
    onCleanup(() => el.removeEventListener('scroll', onScroll));
  });

  // ── Adding material ────────────────────────────────────────────────────

  async function addFiles(files: FileList | File[]) {
    const uid = auth.userId();
    if (!uid) return;
    setNotice(null);
    // New material shows in its own tab.
    showTab('material');
    for (const file of Array.from(files)) {
      const name = file.name.replace(/\.(pdf|md|markdown|txt|tex)$/i, '');
      if (/\.pdf$/i.test(file.name) || file.type === 'application/pdf') {
        const { uploaded } = await addPdfMaterial(db, { owner: uid, course: courseId(), file });
        uploaded.catch((err) => setNotice(`${file.name}: ${err instanceof Error ? err.message : 'upload failed'}`));
      } else if (/\.tex$/i.test(file.name) || file.type === 'text/x-tex' || file.type === 'application/x-tex') {
        await addText(name, await file.text(), 'tex');
      } else if (/\.(md|markdown|txt)$/i.test(file.name) || file.type.startsWith('text/')) {
        await addText(name, await file.text(), /\.txt$/i.test(file.name) ? 'text' : 'markdown');
      } else {
        setNotice(`${file.name} was skipped: add PDFs, LaTeX, Markdown or text files.`);
      }
    }
  }

  async function addText(title: string, content: string, kind: 'text' | 'markdown' | 'tex') {
    const uid = auth.userId();
    if (!uid || !content.trim()) return;
    const id = newId('material');
    await db.create(id, { owner: uid, course: courseId(), title: title || 'Notes', kind, content, status: 'pending' });
    await whenSynced(db);
    await reindexMaterial(db, id).catch((err) => setNotice(`${title}: ${err instanceof Error ? err.message : 'indexing failed'}`));
  }

  /** Uploads a site read from a pick or a drop; one at a time. */
  async function addSite(reading: Promise<SiteBundle>) {
    const uid = auth.userId();
    if (!uid || siteProgress()) return;
    setSiteNotice(null);
    setSiteProgress('Reading the site');
    try {
      const bundle = await reading;
      await uploadSite(db, { owner: uid, course: courseId(), bundle, onProgress: (done, total) => setSiteProgress(`Uploading ${done} of ${total} files`) });
    } catch (err) {
      setSiteNotice(err instanceof Error ? err.message : 'The upload failed.');
    } finally {
      setSiteProgress(null);
    }
  }

  const startDocument = async (engine: Engine) => {
    try {
      navigate(`/documents/${await newDocument(db, { engine, course: courseId() })}`);
    } catch (err) {
      setNotice(err instanceof Error ? err.message : 'The document could not be made.');
    }
  };

  const removeMaterial = async (id: string, title: string) => {
    if (confirm(`Delete “${title}”? Its images and search index go with it.`)) await db.delete('material', id);
  };

  return (
    <Show when={course.data()} fallback={course.isLoading() ? <PageLoader /> : <div class="p-10 text-muted">Course not found.</div>}>
      {(c) => (
        <div
          ref={setPage}
          class="min-h-full"
          onDragOver={(e) => {
            e.preventDefault();
            setDragging(true);
          }}
          onDragLeave={(e) => e.currentTarget === e.target && setDragging(false)}
          onDrop={(e) => {
            e.preventDefault();
            setDragging(false);
            if (!e.dataTransfer?.files.length) return;
            if (tab() === 'sites') void addSite(siteFromDrop(e.dataTransfer));
            else void addFiles(e.dataTransfer.files);
          }}
        >
          <HeaderTitle>
            <div class="flex min-w-0 items-center gap-2">
              <A href="/" class="shrink-0 text-[16px] text-muted transition-colors hover:text-fg max-sm:hidden">
                Home
              </A>
              <span class="text-faint max-sm:hidden">/</span>
              <Folder
                size={19}
                stroke-width={1.6}
                class="shrink-0"
                style={{ color: courseColor(c().color) }}
                fill={courseColor(c().color)}
                fill-opacity="0.16"
                aria-hidden="true"
              />
              <EditableTitle value={c().title} label="Course name" onSave={(title) => db.update('course', c().id, { title })} />
              <CourseSettings course={c()} />
            </div>
          </HeaderTitle>
          <HeaderEndActions>
            <AddMaterial
              onFiles={(files) => void addFiles(files)}
              onSource={() => {
                showTab('sources');
                setAddingSource(true);
              }}
              onDocument={(engine) => void startDocument(engine)}
            />
          </HeaderEndActions>

          <PillTabs tabs={TABS} value={tab()} onChange={showTab} label="Course content" id="course-tab" />

          <div class="page-column">
            <PageHero
              icon={
                <IconTile>
                  <Folder size={23} stroke-width={1.6} style={{ color: courseColor(c().color) }} fill={courseColor(c().color)} fill-opacity="0.16" />
                </IconTile>
              }
              title={c().title}
            >
              <Show when={tab() === 'overview' && c().description}>{c().description}</Show>
            </PageHero>

            <Show when={addingSource()}>
              <AddSourceSheet courseId={c().id} onClose={() => setAddingSource(false)} />
            </Show>
            {/* Remounted per source, so its live queries never switch in place. */}
            <Show when={openSource()} keyed>
              {(f) => <SourceSheet fetcher={f} onClose={() => setOpenSource(null)} />}
            </Show>

            <div role="tabpanel" id="course-tab-panel" aria-labelledby={`course-tab-${tab()}`} class={`rounded-2xl ${dragging() ? 'ring-2 ring-accent/40' : ''}`}>
              <Switch
                fallback={
                  <div class="max-w-3xl">
                    <div class="sticky top-0 z-10 -mx-3 mb-3 mt-6 bg-veil px-3 pb-2 pt-3">
                      <div class="flex items-start justify-end gap-2">
                        <Show when={isSorted(tab()) && tab()} keyed>
                          {(t) => <SortPicker value={sorts()[t as SortedTab]} onChange={(sort) => setSort(t as SortedTab, sort)} />}
                        </Show>
                      </div>
                      {/* The list fades out as it slides under the search. */}
                      <div
                        class={`pointer-events-none absolute inset-x-0 top-full h-6 bg-linear-to-b from-veil to-veil/0 transition-opacity ${scrolled() ? 'opacity-100' : 'opacity-0'}`}
                      />
                    </div>

                    <Switch>
                      <Match when={tab() === 'sites'}>
                        <SitesSection
                          courseId={c().id}
                          courseKey={params.courseKey ?? ''}
                          sort={sorts().sites}
                          dragging={dragging()}
                          progress={siteProgress()}
                          notice={siteNotice()}
                          onFiles={(files) => void addSite(siteFromFiles(files))}
                        />
                      </Match>
                      <Match when={tab() === 'sources'}>
                        <SourcesSection courseId={c().id} onOpen={setOpenSource} onAdd={() => setAddingSource(true)} />
                      </Match>
                      <Match when={tab() === 'material'}>
                        <section class="-mx-3">
                          <Show when={notice()}>
                            <p class="mx-3 mb-2 shrink-0 break-words rounded-xl bg-danger-soft px-3.5 py-2.5 text-[14px] text-danger">{notice()}</p>
                          </Show>

                          {/* Remounted per course and order, so its live queries never switch in place. */}
                          <Show when={`${courseId()}|${sorts().material}`} keyed>
                            {(key) => {
                              const [id, sort] = key.split('|') as [string, Sort];
                              return <MaterialList courseId={id} courseKey={params.courseKey ?? ''} sort={sort} onDelete={removeMaterial} />;
                            }}
                          </Show>
                        </section>
                      </Match>
                    </Switch>
                  </div>
                }
              >
                <Match when={tab() === 'overview'}>
                  <Show when={notice()}>
                    <p class="mt-6 max-w-3xl break-words rounded-xl bg-danger-soft px-3.5 py-2.5 text-[14px] text-danger">{notice()}</p>
                  </Show>
                  <CourseOverview course={c()} courseKey={params.courseKey ?? ''} onTab={showTab} />
                </Match>
                <Match when={tab() === 'sessions'}>
                  <div class="mt-8 max-w-3xl">
                    <SessionsSection courseId={c().id} />
                  </div>
                </Match>
                <Match when={tab() === 'documents'}>
                  <div class="mt-8 max-w-3xl">
                    <div class="mb-3 flex justify-end">
                      <NewDocumentButton course={c().id} quiet label="New document" />
                    </div>
                    <Show when={notice()}>
                      <p class="mb-3 break-words rounded-xl bg-danger-soft px-3.5 py-2.5 text-[14px] text-danger">{notice()}</p>
                    </Show>
                    <DocumentList
                      course={c().id}
                      empty={
                        <EmptyTab title="No documents yet" actions={<NewDocumentButton course={c().id} label="New document" />}>
                          Notes, LaTeX and Typst documents for this course. To answer an exercise sheet, open it under Material and choose Answer.
                        </EmptyTab>
                      }
                    />
                  </div>
                </Match>
              </Switch>
            </div>
          </div>
        </div>
      )}
    </Show>
  );
}

/** Upload material, add a source or start a document, from one button in the top bar. */
function AddMaterial(props: { onFiles: (files: FileList) => void; onSource: () => void; onDocument: (engine: Engine) => void }) {
  const [open, setOpen] = createSignal(false);
  let input!: HTMLInputElement;
  const item = 'flex h-11 w-full items-center gap-2.5 rounded-xl px-3 text-[15px] hover:bg-soft md:h-10';
  return (
    <div class="relative">
      <button type="button" class={pillClass()} aria-label="Add material" aria-haspopup="menu" aria-expanded={open()} onClick={() => setOpen(!open())}>
        <Plus size={17} stroke-width={1.75} />
        <span class="max-sm:hidden">Add</span>
      </button>
      {/* Outside the menu, so closing the menu cannot drop the file picker's result. */}
      <input
        ref={input}
        type="file"
        class="sr-only"
        tabindex="-1"
        multiple
        accept="application/pdf,.pdf,.tex,.md,.markdown,.txt,text/plain,text/markdown,text/x-tex"
        onChange={(e) => {
          if (e.currentTarget.files?.length) props.onFiles(e.currentTarget.files);
          e.currentTarget.value = '';
        }}
      />
      <Show when={open()}>
        <div class="fixed inset-0 z-40" onClick={() => setOpen(false)} />
        <div
          role="menu"
          class="absolute right-0 z-50 mt-2 w-56 rounded-xl border border-line bg-raised p-1.5 shadow-raised"
          onKeyDown={(e) => e.key === 'Escape' && setOpen(false)}
        >
          <button
            type="button"
            role="menuitem"
            class={item}
            onClick={() => {
              setOpen(false);
              input.click();
            }}
          >
            <Upload size={16} stroke-width={1.75} class="text-muted" /> Upload files
          </button>
          <button
            type="button"
            role="menuitem"
            class={item}
            onClick={() => {
              setOpen(false);
              props.onSource();
            }}
          >
            <Radar size={16} stroke-width={1.75} class="text-muted" /> Add a source
          </button>
          <div class="my-1 border-t border-line" />
          <For each={(['markdown', 'latex', 'typst'] as const).map((engine) => ({ engine, look: documentLook({ engine }) }))}>
            {({ engine, look }) => (
              <button
                type="button"
                role="menuitem"
                class={item}
                onClick={() => {
                  setOpen(false);
                  props.onDocument(engine);
                }}
              >
                <look.icon size={16} stroke-width={1.75} style={{ color: look.color }} /> {engine === 'markdown' ? 'New notes' : `New ${look.label} document`}
              </button>
            )}
          </For>
        </div>
      </Show>
    </div>
  );
}

type CourseRow = TableModel<GetTable<typeof schema, 'course'>>;
type FetcherRow = TableModel<GetTable<typeof schema, 'fetcher'>>;

/** The ⋯ button after the course's name and the course settings dialog it opens. */
function CourseSettings(props: { course: CourseRow }) {
  const db = useDb<typeof schema>();
  const navigate = useNavigate();
  const save = (patch: Record<string, unknown>) => db.update('course', props.course.id, patch);
  const [open, setOpen] = createSignal(false);

  return (
    <>
      <IconButton label="Course settings" size="sm" onClick={() => setOpen(true)}>
        <Ellipsis size={18} stroke-width={1.75} />
      </IconButton>
      <Show when={open()}>
        <Sheet title="Course settings" maxWidth="28rem" onClose={() => setOpen(false)}>
          {(close) => (
            <div class="space-y-4">
              <Field label="The tutor speaks">
                <select class={inputClass} value={props.course.language} onChange={(e) => save({ language: e.currentTarget.value })}>
                  <For each={LANGUAGES}>{(l) => <option value={l.code}>{l.label}</option>}</For>
                </select>
              </Field>
              <Field label="Notes for the tutor" hint="ChatGPT follows them in every study session of this course.">
                <textarea
                  class={`${inputClass} min-h-24 resize-y text-[16px] sm:text-[14px]`}
                  placeholder="e.g. The exam is oral. Push me on proofs."
                  value={props.course.tutor_notes ?? ''}
                  onChange={(e) => save({ tutor_notes: e.currentTarget.value.trim() || undefined })}
                />
              </Field>
              <Field label="Description">
                <textarea
                  class={`${inputClass} min-h-16 resize-y text-[16px] sm:text-[14px]`}
                  value={props.course.description ?? ''}
                  onChange={(e) => save({ description: e.currentTarget.value.trim() || undefined })}
                />
              </Field>
              <div>
                <span class="mb-1.5 block text-[13px] text-muted">Color</span>
                <div class="flex flex-wrap gap-1">
                  <For each={Object.keys(COURSE_COLORS) as CourseColor[]}>
                    {(key) => (
                      <button
                        type="button"
                        aria-label={key}
                        aria-pressed={props.course.color === key}
                        onClick={() => save({ color: key })}
                        class="flex h-11 w-11 shrink-0 items-center justify-center rounded-full"
                      >
                        <span class={`h-7 w-7 rounded-full ring-offset-2 ring-offset-surface ${props.course.color === key ? 'ring-2 ring-fg' : ''}`} style={{ background: COURSE_COLORS[key] }} />
                      </button>
                    )}
                  </For>
                </div>
              </div>
              <Button
                variant="ghost"
                size="sm"
                class="-ml-3 text-danger"
                onClick={async () => {
                  if (confirm(`Delete “${props.course.title}” with all its material and study sessions? This cannot be undone.`)) {
                    close();
                    await db.delete('course', props.course.id);
                    navigate('/');
                  }
                }}
              >
                Delete course
              </Button>
            </div>
          )}
        </Sheet>
      </Show>
    </>
  );
}

/** How a tab's list is ordered: a pill in the tab row that opens the native picker. */
function SortPicker(props: { value: Sort; onChange: (sort: Sort) => void }) {
  return (
    <label class={`${buttonClass('ghost', 'sm')} relative shrink-0 cursor-pointer text-muted hover:text-fg max-sm:w-11 max-sm:px-0`} title="Sort">
      <ArrowDownUp size={16} stroke-width={1.75} aria-hidden="true" />
      <span class="hidden sm:inline">{SORTS.find((s) => s.value === props.value)?.label}</span>
      <select
        class="absolute inset-0 cursor-pointer appearance-none opacity-0"
        aria-label="Sort by"
        onChange={(e) => props.onChange(e.currentTarget.value as Sort)}
      >
        <For each={SORTS}>
          {(s) => (
            <option value={s.value} selected={s.value === props.value}>
              {s.label}
            </option>
          )}
        </For>
      </select>
    </label>
  );
}

/** A tab with nothing in it yet, and how to change that. */
function EmptyTab(props: { title: JSX.Element; children: JSX.Element; actions?: JSX.Element }) {
  return (
    <div class="mt-1 rounded-2xl border border-dashed border-line px-4 py-8 text-center sm:px-6 sm:py-10">
      <p class="text-[15px] font-medium">{props.title}</p>
      <p class="mx-auto mt-1 max-w-md text-[14px] text-muted">{props.children}</p>
      <Show when={props.actions}>
        <div class="mt-4 flex flex-wrap justify-center gap-2">{props.actions}</div>
      </Show>
    </div>
  );
}

type MaterialRow = TableModel<GetTable<typeof schema, 'material'>>;

/**
 * The course's material, virtualized and scrolling with the page. By date it
 * comes in live windows in the database's order. By name it is one list
 * sorted here: the database's order would put "Lecture 10" before "Lecture 2".
 */
function MaterialList(props: { courseId: string; courseKey: string; sort: Sort; onDelete: (id: string, title: string) => void }) {
  const db = useDb<typeof schema>();
  const byName = props.sort === 'name';
  const dir = props.sort === 'newest' ? 'desc' : 'asc';
  return (
    <VirtualList
      pageScroll
      aria-label="Lecture material"
      // By name, one window holds every row.
      pageSize={byName ? Infinity : undefined}
      window={(page, size): ListWindow<MaterialRow> => {
        if (!byName) return useQuery(() => qMaterialsPage(db, props.courseId, page, size, dir), { deregisterOnCleanup: true });
        const all = useQuery(() => qMaterials(db, props.courseId), { deregisterOnCleanup: true });
        const sorted = createMemo(() => sortRows(all.data() ?? [], 'name'));
        return { data: sorted, isSettled: () => all.isSettled() };
      }}
      estimateSize={56}
      key={(m) => m.id}
      empty={
        <div class="mx-3">
          <EmptyTab
            title={
              <>
                <span class="sm:hidden">No lecture material yet</span>
                <span class="max-sm:hidden">Drop lecture files here</span>
              </>
            }
          >
            <span class="sm:hidden">Tap + to add PDF slides, Markdown or text notes</span>
            <span class="max-sm:hidden">PDF slides and scripts, LaTeX, Markdown or text notes</span>
          </EmptyTab>
        </div>
      }
    >
      {(m) => (
        <div class="group flex items-center gap-3 rounded-xl px-3 py-2 transition-colors hover:bg-soft">
          <span class="shrink-0 text-faint">
            {m().kind === 'pdf' ? (
              <FileType2 size={18} stroke-width={1.6} />
            ) : m().kind === 'tex' ? (
              <FileCode2 size={18} stroke-width={1.6} />
            ) : (
              <FileText size={18} stroke-width={1.6} />
            )}
          </span>
          <A href={`/courses/${props.courseKey}/materials/${idKey(m().id)}`} class="flex min-w-0 flex-1 items-center gap-3">
            <span class="min-w-0 flex-1">
              <span class="block truncate text-[15px]">{m().title}</span>
              <span class="mt-0.5 flex flex-wrap items-center gap-x-3">
                <StatusText status={m().status} detail={m().status_detail} />
                <Show when={m().page_count}>
                  <span class="text-[13px] text-faint">{m().page_count} pages</span>
                </Show>
                <Show when={m().status === 'ready' && m().chunk_count > 0}>
                  <span class="text-[13px] text-faint">
                    {(m().learned_through ?? -1) < 0 ? 'Not started' : `Reached ${m().learned_through + 1} of ${m().chunk_count} sections`}
                  </span>
                </Show>
                <Show when={m().status === 'failed' && m().error}>
                  <span class="min-w-0 max-w-full truncate text-[13px] text-danger sm:max-w-md" title={m().error ?? ''}>
                    {m().error}
                  </span>
                </Show>
              </span>
            </span>
            <span class="shrink-0 text-[13px] text-faint" title={`Added ${formatDate(m().created_at, true)}`}>
              {formatDate(m().created_at)}
            </span>
          </A>
          <IconButton
            label={`Delete ${m().title}`}
            size="sm"
            class="shrink-0 sm:opacity-0 sm:group-hover:opacity-100 sm:focus:opacity-100"
            onClick={() => props.onDelete(m().id, m().title)}
          >
            <Trash2 size={16} stroke-width={1.75} />
          </IconButton>
        </div>
      )}
    </VirtualList>
  );
}

const sizeLabel = (bytes: number) => (bytes < 1024 * 1024 ? `${Math.max(1, Math.round(bytes / 1024))} KB` : `${(bytes / 1024 / 1024).toFixed(1)} MB`);

/** The course's uploaded static sites, audio and all. */
function SitesSection(props: {
  courseId: string;
  courseKey: string;
  sort: Sort;
  dragging: boolean;
  progress: string | null;
  notice: string | null;
  onFiles: (files: File[]) => void;
}) {
  const db = useDb<typeof schema>();
  const sites = useQuery(() => qSiteList(db, props.courseId));
  const rows = createMemo(() => sortRows(sites.data() ?? [], props.sort));
  const remove = async (id: string, title: string) => {
    if (confirm(`Delete “${title}” and all its files? Its link stops working.`)) await db.delete('site', id);
  };
  let folder!: HTMLInputElement;
  let file!: HTMLInputElement;
  const picked = (e: { currentTarget: HTMLInputElement }) => {
    const files = Array.from(e.currentTarget.files ?? []);
    e.currentTarget.value = '';
    if (files.length) props.onFiles(files);
  };
  const actions = () => (
    <>
      <Button variant="soft" size="sm" class="max-sm:hidden" disabled={!!props.progress} onClick={() => folder.click()}>
        <FolderUp size={16} stroke-width={1.75} /> Upload a folder
      </Button>
      <Button variant="ghost" size="sm" disabled={!!props.progress} onClick={() => file.click()}>
        <Upload size={16} stroke-width={1.75} /> Upload .zip or .html
      </Button>
    </>
  );
  return (
    <section class={`-mx-3 rounded-2xl ${props.dragging ? 'ring-2 ring-accent/40' : ''}`}>
      <input ref={(el) => { folder = el; el.webkitdirectory = true; }} type="file" class="sr-only" tabindex="-1" onChange={picked} />
      <input ref={file} type="file" class="sr-only" tabindex="-1" accept=".zip,.html,.htm,application/zip,text/html" onChange={picked} />
      <Show when={props.progress}>
        <p class="mx-3 mb-2 rounded-xl bg-soft px-3.5 py-2.5 text-[14px] text-muted" role="status">{props.progress}</p>
      </Show>
      <Show when={props.notice}>
        <p class="mx-3 mb-2 break-words rounded-xl bg-danger-soft px-3.5 py-2.5 text-[14px] text-danger">{props.notice}</p>
      </Show>
      <Show
        when={rows().length > 0}
        fallback={
          <Show when={sites.isSettled()}>
            <div class="mx-3">
              <EmptyTab title="No sites yet" actions={actions()}>
                Drop a built website here, its HTML, scripts and audio together. It opens inside the course and has a link you can share.
              </EmptyTab>
            </div>
          </Show>
        }
      >
        <div class="mx-3 mb-2 flex flex-wrap justify-end gap-2">{actions()}</div>
        <For each={rows()}>
          {(site) => (
            <div class="group flex items-center gap-3 rounded-xl px-3 py-2 transition-colors hover:bg-soft">
              <A href={`/courses/${props.courseKey}/sites/${idKey(site.id)}`} class="flex min-w-0 flex-1 items-center gap-3">
                <span class="shrink-0 text-faint">
                  <Globe size={18} stroke-width={1.6} />
                </span>
                <span class="min-w-0 flex-1">
                  <span class="block truncate text-[15px]">{site.title}</span>
                  <span class="mt-0.5 block text-[13px] text-faint">
                    {site.status === 'ready' ? `${site.file_count} ${site.file_count === 1 ? 'file' : 'files'} · ${sizeLabel(site.size)}` : 'Uploading'}
                  </span>
                </span>
                <span class="shrink-0 text-[13px] text-faint" title={`Added ${formatDate(site.created_at, true)}`}>
                  {formatDate(site.created_at)}
                </span>
              </A>
              <IconButton
                label={`Delete ${site.title}`}
                size="sm"
                class="shrink-0 sm:opacity-0 sm:group-hover:opacity-100 sm:focus:opacity-100"
                onClick={() => void remove(site.id, site.title)}
              >
                <Trash2 size={16} stroke-width={1.75} />
              </IconButton>
            </div>
          )}
        </For>
      </Show>
    </section>
  );
}

/** The course's homework: the sheets the student is answering. */
/**
 * A course at a glance: its latest lecture, document and session as cards,
 * then what it holds in folding lists, each leading to its tab.
 */
function CourseOverview(props: { course: CourseRow; courseKey: string; onTab: (tab: Tab) => void }) {
  const db = useDb<typeof schema>();
  const auth = useAuth();
  const recent = useQuery(() => qMaterialsPage(db, props.course.id, 0, 8, 'desc'));
  const all = useQuery(() => (auth.userId() ? qDocuments(db, auth.userId()!) : null));
  const docs = createMemo(() => (all.data() ?? []).filter((d) => !d.deleted_at && d.course === props.course.id));
  const calls = useQuery(() => qCourseCalls(db, props.course.id, 6));

  const cards = createMemo(() =>
    pickCards([
      (recent.data() ?? [])
        .filter((m) => m.status === 'ready')
        .slice(0, 2)
        .map((m) => materialCard(m, m.kind === 'pdf' && m.page_count ? `PDF · ${m.page_count} pages` : `Added ${ago(m.created_at)}`)),
      docs()
        .slice(0, 2)
        .map((d) => documentCard(d, `${documentLook(d).label} · edited ${ago(d.updated_at)}`)),
      (calls.data() ?? [])
        .filter((c) => c.recap)
        .slice(0, 1)
        .map((c) => callCard(c, props.course.title, `Session · ${ago(c.started_at)}`)),
    ]),
  );
  const empty = () =>
    recent.isSettled() && calls.isSettled() && !all.isLoading() && !(recent.data() ?? []).length && !docs().length && !(calls.data() ?? []).length;
  const allOf = (tab: Tab, label: string) => (
    <button type="button" class="text-[14px] text-faint transition-colors hover:text-fg" onClick={() => props.onTab(tab)}>
      {label}
    </button>
  );
  const tinted = (color: string, el: JSX.Element) => <span style={{ color }}>{el}</span>;

  return (
    <>
      <Show when={cards().length > 0}>
        <CardBand label="Latest in this course" items={cards()} />
      </Show>

      <Show when={empty()}>
        <div class="mt-10 max-w-3xl">
          <EmptyTab
            title={
              <>
                <span class="sm:hidden">Nothing here yet</span>
                <span class="max-sm:hidden">Drop lecture files here</span>
              </>
            }
            actions={<NewDocumentButton course={props.course.id} label="New document" />}
          >
            PDF slides and scripts, LaTeX, Markdown or text notes become the course's material. Or add them with + Add.
          </EmptyTab>
        </div>
      </Show>

      <Show when={(recent.data() ?? []).length > 0}>
        <ListSection id="course-lectures" title="Material" end={allOf('material', 'All material')}>
          <For each={recent.data() ?? []}>
            {(m) => (
              <ListRow
                href={`/courses/${props.courseKey}/materials/${idKey(m.id)}`}
                icon={tinted(kindColor(m.kind), m.kind === 'tex' ? <FileCode2 size={20} stroke-width={1.6} /> : <FileText size={20} stroke-width={1.6} />)}
                label={m.title}
                meta={m.status === 'ready' ? ago(m.created_at) : m.status === 'failed' ? 'Needs a fix' : 'Processing'}
              />
            )}
          </For>
        </ListSection>
      </Show>

      <Show when={docs().length > 0}>
        <ListSection id="course-documents" title="Documents" end={allOf('documents', 'All documents')}>
          <For each={docs().slice(0, 8)}>
            {(d) => {
              const look = documentLook(d);
              return <ListRow href={documentPath(d.id)} icon={tinted(look.color, <look.icon size={20} stroke-width={1.6} />)} label={d.name} meta={ago(d.updated_at)} />;
            }}
          </For>
        </ListSection>
      </Show>

      <Show when={(calls.data() ?? []).length > 0}>
        <ListSection id="course-sessions" title="Sessions" end={allOf('sessions', 'All sessions')}>
          <For each={calls.data() ?? []}>
            {(c) => (
              <ListRow
                href={`/calls/${idKey(c.id)}`}
                icon={tinted(kindColor('session'), modeIcon(c.mode, { size: 20, 'stroke-width': 1.6 }))}
                label={`${modeLabel(c.mode)}: ${c.material?.title ?? 'Whole course'}`}
                meta={ago(c.started_at)}
              />
            )}
          </For>
        </ListSection>
      </Show>
    </>
  );
}

/** The course's study sessions, newest first: saved by ChatGPT with their recap, or earlier voice calls. */
function SessionsSection(props: { courseId: string }) {
  const db = useDb<typeof schema>();
  const calls = useQuery(() => qCourseCalls(db, props.courseId));
  return (
    <Show
      when={(calls.data() ?? []).length > 0}
      fallback={
        <Show when={calls.isSettled()}>
          <EmptyTab
            title="No sessions yet"
            actions={
              <A href="/settings" class={buttonClass('soft', 'sm')}>
                Connect ChatGPT
              </A>
            }
          >
            Study this course in ChatGPT and ask it to save the session: it shows up here with its recap.
          </EmptyTab>
        </Show>
      }
    >
      <section class="-mx-3">
        <For each={calls.data() ?? []}>
          {(call) => (
            <A href={`/calls/${idKey(call.id)}`} class="flex items-center gap-3 rounded-xl px-3 py-2.5 transition-colors hover:bg-soft">
              <span class="shrink-0" style={{ color: kindColor('session') }}>
                {modeIcon(call.mode, { size: 18, 'stroke-width': 1.6 })}
              </span>
              <span class="min-w-0 flex-1">
                <span class="block truncate text-[15px]">
                  {modeLabel(call.mode)}: {call.material?.title ?? 'Whole course'}
                  {viaLabel(call.assistant)}
                </span>
                <Show when={call.recap}>
                  <span class="block truncate text-[13px] text-muted">Recap ready</span>
                </Show>
              </span>
              <span class="shrink-0 text-[13px] text-faint">{formatDate(call.started_at, true)}</span>
            </A>
          )}
        </For>
      </section>
    </Show>
  );
}
