import { A, useNavigate } from '@solidjs/router';
import { createMemo, createSignal, For, Match, Show, Switch } from 'solid-js';
import { useDb, useQuery } from '@spooky-sync/client-solid';
import { AudioLines, Folder, Plus, TriangleAlert } from 'lucide-solid';
import type { schema } from '../schema.gen';
import { useAuth } from '../lib/auth';
import { idKey, newId } from '../lib/ids';
import { modeLabel } from '../lib/modes';
import { COURSE_COLORS, courseColor, type CourseColor } from '../lib/palette';
import { qAttention, qCourses, qDocuments, qRecentCalls, qRecentMaterials } from '../lib/query';
import { useChatGPTGuide } from '../components/ChatGPTGuide';
import { HeaderEndActions, HeaderTitle } from '../components/HeaderSlot';
import { Logo } from '../components/TopBar';
import { callCard, documentCard, materialCard, modeIcon, pickCards } from '../components/cards';
import { ago, ListRow, ListSection, PageHero, pillClass, PillTabs } from '../components/page';
import { CardBand } from '../components/CardBand';
import { Button, buttonClass, greeting, NoticeCard } from '../components/ui';

const TABS = [
  { value: 'overview', label: 'Overview' },
  { value: 'courses', label: 'Courses' },
] as const;
type Tab = (typeof TABS)[number]['value'];

export default function Home() {
  const db = useDb<typeof schema>();
  const auth = useAuth();
  const navigate = useNavigate();
  const uid = () => auth.userId();
  const courses = useQuery(() => (uid() ? qCourses(db, uid()!) : null));
  const attention = useQuery(() => (uid() ? qAttention(db, uid()!) : null));
  const calls = useQuery(() => (uid() ? qRecentCalls(db, uid()!) : null));
  const documents = useQuery(() => (uid() ? qDocuments(db, uid()!) : null));
  const materials = useQuery(() => (uid() ? qRecentMaterials(db, uid()!) : null));
  const guide = useChatGPTGuide();
  const [dismissed, setDismissed] = createSignal<string[]>([]);
  const [tab, setTab] = createSignal<Tab>('overview');
  const [creating, setCreating] = createSignal(false);

  const failed = () => (attention.data() ?? []).filter((m) => m.status === 'failed' && !dismissed().includes(m.id));
  const firstName = () => auth.user()?.name?.split(' ')[0];
  const courseTitle = (id: string) => (courses.data() ?? []).find((c) => String(c.id) === String(id))?.title;

  // Where you left off: the latest lecture, document and session, each with its first lines.
  const cards = createMemo(() =>
    pickCards([
      (materials.data() ?? []).map((m) => materialCard(m, [courseTitle(m.course), ago(m.updated_at)].filter(Boolean).join(' · '))),
      (documents.data() ?? [])
        .filter((d) => !d.deleted_at)
        .slice(0, 2)
        .map((d) => documentCard(d, [d.course ? courseTitle(d.course) : null, ago(d.updated_at)].filter(Boolean).join(' · '))),
      (calls.data() ?? [])
        .filter((c) => c.recap)
        .slice(0, 2)
        .map((c) => callCard(c, c.course?.title, [c.course?.title, ago(c.started_at)].filter(Boolean).join(' · '))),
    ]),
  );

  const createCourse = async (title: string) => {
    if (!uid() || !title.trim()) return;
    const colors = Object.keys(COURSE_COLORS) as CourseColor[];
    const id = newId('course');
    await db.create(id, { owner: uid()!, title: title.trim(), color: colors[(courses.data()?.length ?? 0) % colors.length], language: 'en' });
    navigate(`/courses/${idKey(id)}`);
  };

  return (
    <div>
      <HeaderTitle>
        <span class="inline-flex min-w-0 items-center gap-2.5 text-[16px] font-medium tracking-tight">
          <Logo class="h-5 w-5 rounded-[5px]" /> Home
        </span>
      </HeaderTitle>
      <HeaderEndActions>
        <button
          type="button"
          class={pillClass()}
          aria-label="Add a course"
          onClick={() => {
            setTab('overview');
            setCreating(true);
          }}
        >
          <Plus size={17} stroke-width={1.75} /> <span class="max-sm:hidden">Add</span>
        </button>
      </HeaderEndActions>

      <PillTabs tabs={TABS} value={tab()} onChange={setTab} label="Home" id="home-tab" />

      <div class="page-column" role="tabpanel" id="home-tab-panel" aria-labelledby={`home-tab-${tab()}`}>
        <PageHero icon={<Logo class="h-10 w-10 rounded-[10px]" />} title={<>{greeting()}<Show when={firstName()}>, {firstName()}</Show></>}>
          <Show when={(courses.data() ?? []).length === 0 && !courses.isLoading()}>Add your lecture material, then study it with ChatGPT.</Show>
        </PageHero>

        <Switch>
          <Match when={tab() === 'overview'}>
            <Show when={cards().length > 0}>
              <CardBand label="Where you left off" items={cards()} />
            </Show>

            <Show when={(courses.data() ?? []).length > 0 && !guide.connected()}>
              <NoticeCard
                class="mt-10 max-w-3xl"
                icon={<AudioLines size={20} stroke-width={1.75} />}
                title="Study by voice in ChatGPT"
                description="Connect once, then ask ChatGPT voice for your course. Your progress stays in sync."
              >
                <Button onClick={guide.open}>Connect ChatGPT</Button>
              </NoticeCard>
            </Show>

            <Show when={failed().length > 0}>
              <div class="mt-4 max-w-3xl space-y-3">
                <For each={failed()}>
                  {(m) => (
                    <NoticeCard
                      icon={<TriangleAlert size={20} stroke-width={1.75} />}
                      title={`${m.title} could not be processed`}
                      description={m.error ?? 'Something went wrong while reading this material.'}
                      tone="attention"
                    >
                      <A href={`/courses/${idKey(m.course)}/materials/${idKey(m.id)}`} class={buttonClass('solid')}>
                        Review
                      </A>
                      <A href={`/courses/${idKey(m.course)}?tab=material`} class={buttonClass('soft')}>
                        Upload again
                      </A>
                      <Button variant="ghost" class="ml-auto" onClick={() => setDismissed([...dismissed(), m.id])}>
                        Dismiss
                      </Button>
                    </NoticeCard>
                  )}
                </For>
              </div>
            </Show>

            <ListSection id="home-courses" title="Courses">
              <For each={courses.data() ?? []}>
                {(c) => (
                  <ListRow
                    href={`/courses/${idKey(c.id)}`}
                    icon={<Folder size={20} stroke-width={1.6} style={{ color: courseColor(c.color) }} fill={courseColor(c.color)} fill-opacity="0.16" />}
                    label={c.title}
                    title={c.description ?? undefined}
                  />
                )}
              </For>
              <NewCourseRow open={creating()} onOpen={() => setCreating(true)} onClose={() => setCreating(false)} onCreate={createCourse} />
            </ListSection>

            <Show when={(calls.data() ?? []).length > 0}>
              <ListSection id="home-sessions" title="Recent sessions">
                <For each={calls.data() ?? []}>
                  {(c) => (
                    <ListRow
                      href={`/calls/${idKey(c.id)}`}
                      icon={<span style={{ color: courseColor(c.course?.color) }}>{modeIcon(c.mode, { size: 20, 'stroke-width': 1.6 })}</span>}
                      label={`${modeLabel(c.mode)}: ${c.material?.title ?? c.course?.title ?? 'Course'}`}
                      meta={ago(c.started_at)}
                    />
                  )}
                </For>
              </ListSection>
            </Show>
          </Match>

          <Match when={tab() === 'courses'}>
            <div class="mt-10 grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
              <For each={courses.data() ?? []}>
                {(c) => (
                  <A href={`/courses/${idKey(c.id)}`} class="block min-w-0 rounded-[10px] border border-[var(--card-edge)] bg-card p-5 transition-colors hover:border-line-strong">
                    <Folder size={22} stroke-width={1.6} style={{ color: courseColor(c.color) }} fill={courseColor(c.color)} fill-opacity="0.16" />
                    <h3 class="mt-4 truncate text-[16px] font-medium">{c.title}</h3>
                    <p class="mt-1 line-clamp-2 text-[14px] text-muted">{c.description || 'Lecture material'}</p>
                  </A>
                )}
              </For>
              <button
                type="button"
                class="flex min-h-[8.5rem] flex-col items-start rounded-[10px] border border-dashed border-line-strong p-5 text-left transition-colors hover:bg-soft"
                onClick={() => {
                  setTab('overview');
                  setCreating(true);
                }}
              >
                <Plus size={22} stroke-width={1.5} class="text-muted" />
                <h3 class="mt-4 text-[16px] font-medium">Create a course</h3>
                <p class="mt-1 text-[14px] text-muted">Slides, notes and scripts for one class</p>
              </button>
            </div>
          </Match>
        </Switch>
      </div>
    </div>
  );
}

/** The last row of the course list: "New course", which turns into its name field. */
function NewCourseRow(props: { open: boolean; onOpen: () => void; onClose: () => void; onCreate: (title: string) => Promise<void> }) {
  const [title, setTitle] = createSignal('');
  return (
    <Show
      when={props.open}
      fallback={<ListRow onClick={props.onOpen} icon={<Plus size={20} stroke-width={1.6} class="text-muted" />} label="New course" muted />}
    >
      <li class="min-w-0">
        <form
          class="-ml-2.5 flex h-11 items-center gap-2.5 rounded-[9px] bg-surface px-2.5 shadow-card ring-1 ring-line"
          onSubmit={(e) => {
            e.preventDefault();
            void props.onCreate(title());
          }}
        >
          <Plus size={20} stroke-width={1.6} class="shrink-0 text-muted" />
          <input
            class="min-w-0 flex-1 bg-transparent text-[16px] outline-none placeholder:text-faint"
            placeholder="Course name, e.g. Linear Algebra"
            value={title()}
            onInput={(e) => setTitle(e.currentTarget.value)}
            onKeyDown={(e) => e.key === 'Escape' && props.onClose()}
            onBlur={() => !title().trim() && props.onClose()}
            aria-label="Course name"
            ref={(el) => queueMicrotask(() => el.focus())}
          />
          <Button type="submit" size="sm" disabled={!title().trim()}>
            Create
          </Button>
        </form>
      </li>
    </Show>
  );
}
