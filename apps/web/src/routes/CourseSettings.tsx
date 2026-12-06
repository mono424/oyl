import { A, useNavigate, useParams, useSearchParams } from '@solidjs/router';
import { createSignal, For, type JSX, Show } from 'solid-js';
import { type GetTable, type TableModel, useDb } from '@spooky-sync/client-solid';
import { Folder } from 'lucide-solid';
import type { schema } from '../schema.gen';
import { useAuth } from '../lib/auth';
import { COURSE_COLORS, courseColor, LANGUAGES, type CourseColor } from '../lib/palette';
import { useCourse } from '../lib/query';
import { Button, Field, inputClass, PageLoader } from '../components/ui';
import { HeaderTitle } from '../components/HeaderSlot';
import { AddSourceSheet, SourceSheet, SourcesSection } from '../components/Sources';
import { IconTile, PageHero } from '../components/page';

type CourseRow = TableModel<GetTable<typeof schema, 'course'>>;
type FetcherRow = TableModel<GetTable<typeof schema, 'fetcher'>>;

/**
 * A course's settings: how the tutor works, how the course looks, and the
 * sources that keep its material up to date. `?add=source` opens the sheet
 * to add one (the course's + Add menu links here).
 */
export default function CourseSettingsPage() {
  const params = useParams();
  const db = useDb<typeof schema>();
  const auth = useAuth();
  const courseId = () => `course:${params.courseKey}`;
  const course = useCourse(db, auth.userId, courseId);
  const [search, setSearch] = useSearchParams();
  const adding = () => search.add === 'source';
  const [openSource, setOpenSource] = createSignal<FetcherRow | null>(null);
  const coursePath = () => `/courses/${params.courseKey}`;

  return (
    <Show when={course.data()} fallback={course.isLoading() ? <PageLoader /> : <div class="p-10 text-muted">Course not found.</div>}>
      {(c) => (
        <div class="min-h-full">
          <HeaderTitle>
            <div class="flex min-w-0 items-center gap-2 text-[16px]">
              <A href="/" class="shrink-0 text-muted transition-colors hover:text-fg max-sm:hidden">
                Home
              </A>
              <span class="text-faint max-sm:hidden">/</span>
              <A href={coursePath()} class="min-w-0 truncate text-muted transition-colors hover:text-fg">
                {c().title}
              </A>
              <span class="text-faint">/</span>
              <span class="shrink-0 font-medium">Settings</span>
            </div>
          </HeaderTitle>

          <div class="page-column">
            <PageHero
              icon={
                <IconTile>
                  <Folder size={23} stroke-width={1.6} style={{ color: courseColor(c().color) }} fill={courseColor(c().color)} fill-opacity="0.16" />
                </IconTile>
              }
              title="Course settings"
            >
              {c().title}
            </PageHero>

            <Section title="Tutor">
              <CourseFields course={c()} />
            </Section>

            <Section title="Sources" hint="Course websites and folders Oyl checks for new material.">
              <div class="-mx-3">
                <SourcesSection courseId={c().id} onOpen={setOpenSource} onAdd={() => setSearch({ add: 'source' }, { replace: true })} />
              </div>
            </Section>

            <Section title="Danger zone">
              <DeleteCourse course={c()} />
            </Section>

            <Show when={adding()}>
              <AddSourceSheet courseId={c().id} onClose={() => setSearch({ add: undefined }, { replace: true })} />
            </Show>
            {/* Remounted per source, so its live queries never switch in place. */}
            <Show when={openSource()} keyed>
              {(f) => <SourceSheet fetcher={f} onClose={() => setOpenSource(null)} />}
            </Show>
          </div>
        </div>
      )}
    </Show>
  );
}

function Section(props: { title: string; hint?: string; children: JSX.Element }) {
  return (
    <section class="mt-12 max-w-3xl sm:mt-14" aria-label={props.title}>
      <h2 class="text-[19px] font-medium tracking-[-0.015em]">{props.title}</h2>
      <Show when={props.hint}>
        <p class="mt-1 text-[14px] text-muted">{props.hint}</p>
      </Show>
      <div class="mt-4">{props.children}</div>
    </section>
  );
}

/** Language, notes for the tutor, description and color: each saves as it changes. */
function CourseFields(props: { course: CourseRow }) {
  const db = useDb<typeof schema>();
  const save = (patch: Record<string, unknown>) => db.update('course', props.course.id, patch);
  return (
    <div class="max-w-xl space-y-4">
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
                <span
                  class={`h-7 w-7 rounded-full ring-offset-2 ring-offset-canvas ${props.course.color === key ? 'ring-2 ring-fg' : ''}`}
                  style={{ background: COURSE_COLORS[key] }}
                />
              </button>
            )}
          </For>
        </div>
      </div>
    </div>
  );
}

function DeleteCourse(props: { course: CourseRow }) {
  const db = useDb<typeof schema>();
  const navigate = useNavigate();
  return (
    <div class="flex flex-wrap items-center justify-between gap-3 rounded-[10px] border border-line px-4 py-3">
      <p class="text-[14px] text-muted">Deletes the course with all its material, sources and study sessions. This cannot be undone.</p>
      <Button
        variant="ghost"
        size="sm"
        class="text-danger"
        onClick={async () => {
          if (confirm(`Delete “${props.course.title}” with all its material and study sessions? This cannot be undone.`)) {
            await db.delete('course', props.course.id);
            navigate('/');
          }
        }}
      >
        Delete course
      </Button>
    </div>
  );
}
