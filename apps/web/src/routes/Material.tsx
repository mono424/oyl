import { A, useNavigate, useParams, useSearchParams } from '@solidjs/router';
import { createEffect, createMemo, createSignal, For, Show, type JSX } from 'solid-js';
import { useDb, useQuery } from '@spooky-sync/client-solid';
import { Download, NotebookPen, Pencil, PenLine } from 'lucide-solid';
import type { schema } from '../schema.gen';
import { PROGRESS_JOB, reindexMaterial, saveLectureProgress } from '../lib/jobs';
import { chunkMarkdown, chunkPages, lectureMarkdown } from '../../../../shared/lecture';
import { idString, whenSynced } from '../lib/ids';
import { renderMarkdown } from '../lib/markdown';
import { firstRow, qDocuments, qMaterial, qMaterialJobs } from '../lib/query';
import { documentFromMaterial, homeworkFromSheet } from '../lib/docs';
import { useAuth } from '../lib/auth';
import { Button, inputClass, Loader, PageLoader, StatusText } from '../components/ui';
import { HeaderActions, HeaderTitle } from '../components/HeaderSlot';
import { CourseCrumb } from '../components/CourseCrumb';
import { LecturePlace } from '../components/LecturePlace';
import { PdfViewer } from '../components/PdfViewer';
import { documentLook, documentPath } from '../components/DocumentList';

export default function MaterialPage() {
  const params = useParams();
  const [search] = useSearchParams();
  const db = useDb<typeof schema>();
  const material = firstRow(useQuery(() => qMaterial(db, `material:${params.materialKey}`)));
  // The latest progress saves, to see whether the one just sent failed.
  const progressJobs = useQuery(() => qMaterialJobs(db, `material:${params.materialKey}`, PROGRESS_JOB));
  // A PDF shows the original; its text is derived from it, for the tutor and search.
  const isPdf = () => material.data()?.kind === 'pdf';
  // LaTeX source: shown rendered, edited as source.
  const isTex = () => material.data()?.kind === 'tex';
  // ?page=N from a citation link.
  const page = () => Number(Array.isArray(search.page) ? search.page[0] : search.page) || null;

  const [editing, setEditing] = createSignal(false);
  const [draft, setDraft] = createSignal('');
  const [title, setTitle] = createSignal('');
  const [saving, setSaving] = createSignal(false);
  const [progressThrough, setProgressThrough] = createSignal<number | null>(null);
  // The job saving the place, until it succeeds or fails.
  const [progressJob, setProgressJob] = createSignal<string | null>(null);
  const [progressError, setProgressError] = createSignal<string | null>(null);

  // The Markdown sections and search use: LaTeX is converted (shared/latex.ts).
  const text = createMemo(() => lectureMarkdown(material.data()?.kind ?? 'markdown', material.data()?.content ?? ''));
  const html = createMemo(() => renderMarkdown(text()));
  const sections = createMemo(() => chunkMarkdown(text()));
  const sectionPages = createMemo(() => chunkPages(text(), sections()));
  const progressVersion = createMemo(() => {
    const m = material.data();
    return m ? `${m.id}:${m.index_rev}:${m.learned_through}` : '';
  });
  createEffect(() => {
    progressVersion();
    setProgressThrough(null);
    setProgressError(null);
    setProgressJob(null);
  });
  const selectedThrough = () => progressThrough() ?? material.data()?.learned_through ?? -1;
  createEffect(() => {
    const id = progressJob();
    const job = id ? progressJobs.data()?.find((j) => idString(j.id) === id) : undefined;
    if (job?.status === 'success') setProgressJob(null);
    if (job?.status === 'failed') {
      setProgressJob(null);
      setProgressThrough(null);
      setProgressError('Progress could not be saved. Reload the lecture and try again.');
    }
  });

  // Shown until the saved place syncs back; a failed save falls back to it.
  const saveProgress = async (through: number) => {
    const m = material.data();
    if (!m) return;
    setProgressThrough(through);
    setProgressError(null);
    try {
      setProgressJob(await saveLectureProgress(db, m.id, { through, rev: m.index_rev }));
    } catch (err) {
      setProgressThrough(null);
      setProgressError(err instanceof Error ? err.message : 'Progress could not be saved. Try again.');
    }
  };

  const edit = () => {
    setDraft(material.data()?.content ?? '');
    setTitle(material.data()?.title ?? '');
    setEditing(true);
  };

  const save = async () => {
    const m = material.data();
    if (!m) return;
    setSaving(true);
    try {
      const contentChanged = m.kind !== 'pdf' && draft() !== m.content;
      await db.update('material', m.id, { title: title().trim() || m.title, ...(contentChanged ? { content: draft() } : {}) });
      setEditing(false);
      if (contentChanged) {
        await whenSynced(db);
        await reindexMaterial(db, m.id);
      }
    } finally {
      setSaving(false);
    }
  };

  const meta = () => {
    const m = material.data();
    if (!m) return '';
    return [m.source_name, m.page_count ? `${m.page_count} pages` : null, m.image_count ? `${m.image_count} images` : null]
      .filter(Boolean)
      .join(', ');
  };

  const place = (cls?: string): JSX.Element => (
    <Show when={material.data()?.status === 'ready' && sections().length > 0}>
      <LecturePlace
        class={cls}
        sections={sections()}
        pages={sectionPages()}
        value={selectedThrough()}
        saving={progressJob() !== null}
        disabled={sections().length !== material.data()?.chunk_count}
        error={progressError()}
        onChange={saveProgress}
      />
    </Show>
  );

  return (
    <Show when={material.data()} fallback={material.isLoading() ? <PageLoader /> : <div class="p-10 text-muted">Material not found.</div>}>
      {(m) => (
        <div class="min-h-full min-w-0">
          <HeaderTitle>
            <div class="flex min-w-0 items-center gap-2">
              <CourseCrumb courseKey={params.courseKey ?? ''} tab="material" />
              <span class="text-faint">/</span>
              <span class="min-w-0 truncate text-[16px] font-medium tracking-tight max-sm:hidden">{m().title}</span>
            </div>
          </HeaderTitle>
          <HeaderActions>
            <div class="header-column flex min-w-0 flex-1 items-center gap-2 pl-2">
              <span class="pointer-events-auto hidden min-w-0 truncate md:inline-flex">
                <StatusText status={m().status} detail={m().status_detail} />
              </span>
              <div class="pointer-events-auto ml-auto flex shrink-0 items-center gap-2">
                <Show when={!editing()}>
                  <WriteMenu material={m()} />
                </Show>
                <Show
                  when={editing()}
                  fallback={
                    <Button variant="soft" size="sm" class="max-sm:w-11 max-sm:px-0" onClick={edit} aria-label={isPdf() ? 'Rename' : 'Edit'}>
                      <Pencil size={14} stroke-width={1.75} /> <span class="hidden sm:inline">{isPdf() ? 'Rename' : 'Edit'}</span>
                    </Button>
                  }
                >
                  <Button variant="ghost" size="sm" onClick={() => setEditing(false)}>
                    Cancel
                  </Button>
                  <Button size="sm" disabled={saving()} onClick={save}>
                    <Show when={saving()} fallback="Save">
                      <Loader size={4} label="Saving" class="text-on-solid" />
                    </Show>
                  </Button>
                </Show>
              </div>
            </div>
          </HeaderActions>

          <Show
            when={editing()}
            fallback={
              <article class={`mx-auto w-full min-w-0 px-4 pb-12 pt-6 sm:px-8 sm:pt-5 ${isPdf() ? 'max-w-5xl' : 'max-w-3xl'}`}>
                <h1 class="break-words text-[24px] font-medium leading-tight tracking-[-0.022em] sm:text-[32px]">{m().title}</h1>
                <Show when={meta() || m().source_url || isTex()}>
                  <p class="mt-1.5 break-words text-[14px] text-muted">
                    {meta()}
                    <Show when={isTex()}>
                      {meta() ? ' · ' : ''}
                      <button type="button" class="inline-flex items-center gap-1 underline decoration-line-strong underline-offset-2 hover:text-fg" onClick={() => downloadTex(m().title, m().content)}>
                        <Download size={13} stroke-width={1.75} /> Download .tex
                      </button>
                    </Show>
                    <Show when={m().source_url}>
                      {(url) => (
                        <>
                          {meta() || isTex() ? ' · ' : ''}
                          <a href={url()} target="_blank" rel="noopener noreferrer" class="underline decoration-line-strong underline-offset-2 hover:text-fg">
                            Open the original
                          </a>
                        </>
                      )}
                    </Show>
                  </p>
                </Show>
                <div class="mt-2 md:hidden">
                  <StatusText status={m().status} detail={m().status_detail} />
                </div>
                {place('mt-4 max-w-sm')}
                <div class="mt-8">
                  <Show
                    when={isPdf()}
                    fallback={
                      <Show
                        when={m().content.trim()}
                        fallback={
                          <p class="break-words text-muted">
                            {m().status === 'failed' ? `Processing failed: ${m().error ?? 'unknown error'}. Upload the file again to retry.` : ''}
                          </p>
                        }
                      >
                        <div class="lecture" innerHTML={html()} />
                      </Show>
                    }
                  >
                    <Show when={m().status === 'failed'}>
                      <p class="mb-4 break-words text-[14px] text-muted" role="alert">
                        {`Processing failed: ${m().error ?? 'unknown error'}. Upload the file again as new material to retry.`}
                      </p>
                    </Show>
                    {/* The PDF is stored before it is converted, so it can be read right away. */}
                    <Show
                      when={m().source_size}
                      fallback={
                        <Show when={m().status !== 'failed'}>
                          <div class="flex justify-center py-10">
                            <Loader size={7} pattern="upload" label="Uploading the PDF" />
                          </div>
                        </Show>
                      }
                    >
                      <PdfViewer materialId={m().id} size={m().source_size} fileName={m().source_name} page={page()} />
                    </Show>
                  </Show>
                </div>
              </article>
            }
          >
            <div class={`mx-auto w-full min-w-0 space-y-3 px-4 py-6 sm:px-8 sm:pb-8 sm:pt-5 ${isTex() ? 'max-w-7xl' : 'max-w-4xl'}`}>
              <input class={`${inputClass} text-[18px] font-semibold`} value={title()} onInput={(e) => setTitle(e.currentTarget.value)} aria-label="Title" />
              <Show
                when={!isPdf()}
                fallback={<p class="text-[13px] text-muted">The PDF is kept as uploaded. Its text comes from the file, so only the title can change.</p>}
              >
                <textarea
                  class={`${inputClass} min-h-[65dvh] resize-y font-mono text-[16px] leading-relaxed sm:min-h-[70vh] sm:text-[13px]`}
                  value={draft()}
                  onInput={(e) => setDraft(e.currentTarget.value)}
                  aria-label={isTex() ? 'Content (LaTeX)' : 'Content (Markdown)'}
                />
                <p class="text-[13px] text-muted">
                  {isTex()
                    ? 'LaTeX. Saving rebuilds the search index the tutor uses; \\newcommand macros work in the math.'
                    : 'Markdown. Saving rebuilds the search index the tutor uses. Images look like ![caption](asset:…); keep those lines to keep the image.'}
                </p>
              </Show>
            </div>
          </Show>
        </div>
      )}
    </Show>
  );
}

/** Saves a LaTeX material's source as a .tex file. */
function downloadTex(title: string, content: string) {
  const url = URL.createObjectURL(new Blob([content], { type: 'text/x-tex' }));
  const a = document.createElement('a');
  a.href = url;
  a.download = `${title.replace(/[\\/:*?"<>|]+/g, ' ').trim() || 'document'}.tex`;
  a.click();
  setTimeout(() => URL.revokeObjectURL(url), 1000);
}

/**
 * Writing from a material: the documents already started from it, answering
 * it as an exercise sheet, or a document started from its text (a draft, a
 * proposal) with the papers it mentions in its bibliography.
 */
function WriteMenu(props: { material: { id: unknown; course: unknown; title: string; kind: string; content: string } }) {
  const db = useDb<typeof schema>();
  const auth = useAuth();
  const navigate = useNavigate();
  const docs = useQuery(() => (auth.userId() ? qDocuments(db, auth.userId()!) : null));
  const started = createMemo(() => (docs.data() ?? []).filter((d) => !d.deleted_at && idString(d.source) === idString(props.material.id)));
  const [open, setOpen] = createSignal(false);
  const [busy, setBusy] = createSignal(false);
  const material = () => ({ id: idString(props.material.id), course: idString(props.material.course), title: props.material.title, kind: props.material.kind, content: props.material.content });
  const start = async (make: () => Promise<string>) => {
    setOpen(false);
    if (busy()) return;
    setBusy(true);
    try {
      navigate(`/documents/${await make()}`);
    } finally {
      setBusy(false);
    }
  };
  const item = 'flex h-11 w-full items-center gap-2.5 rounded-lg px-3 text-left text-[15px] hover:bg-soft md:h-10';
  return (
    <div class="relative">
      <Button variant="soft" size="sm" class="max-sm:w-11 max-sm:px-0" disabled={busy()} aria-haspopup="menu" aria-expanded={open()} onClick={() => setOpen(!open())}>
        <PenLine size={14} stroke-width={1.75} /> <span class="hidden sm:inline">Write</span>
      </Button>
      <Show when={open()}>
        <div class="fixed inset-0 z-40" onClick={() => setOpen(false)} />
        <div role="menu" class="absolute right-0 z-50 mt-2 w-72 rounded-xl border border-line bg-raised p-1.5 shadow-raised" onKeyDown={(e) => e.key === 'Escape' && setOpen(false)}>
          <For each={started()}>
            {(d) => {
              const look = documentLook(d);
              return (
                <A href={documentPath(d.id)} role="menuitem" class={item} onClick={() => setOpen(false)}>
                  <look.icon size={16} stroke-width={1.75} style={{ color: look.color }} />
                  <span class="min-w-0 flex-1 truncate">{d.name}</span>
                  <span class="text-[12px] text-faint">{look.label}</span>
                </A>
              );
            }}
          </For>
          <Show when={started().length}>
            <div class="my-1 border-t border-line" />
          </Show>
          <button type="button" role="menuitem" class={item} onClick={() => void start(() => homeworkFromSheet(db, material()))}>
            <NotebookPen size={16} stroke-width={1.75} class="text-muted" /> Answer this sheet
          </button>
          <button type="button" role="menuitem" class={item} onClick={() => void start(() => documentFromMaterial(db, material()))}>
            <PenLine size={16} stroke-width={1.75} class="text-muted" /> Write a document from it
          </button>
        </div>
      </Show>
    </div>
  );
}
