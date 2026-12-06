import { A, useLocation, useNavigate } from '@solidjs/router';
import { type Component, createEffect, createMemo, createSignal, For, type JSX, onCleanup, Show } from 'solid-js';
import { useDb, useQuery } from '@spooky-sync/client-solid';
import {
  ArrowLeft,
  AudioLines,
  ChevronDown,
  FileText,
  FileType2,
  Folder,
  House,
  LayoutGrid,
  LogOut,
  type LucideProps,
  Moon,
  PenLine,
  Plus,
  Search,
  Settings2,
  PanelLeftClose,
  Sun,
} from 'lucide-solid';
import type { GetTable, TableModel } from '@spooky-sync/client-solid';
import type { schema } from '../schema.gen';
import { useAuth } from '../lib/auth';
import { idKey, newId } from '../lib/ids';
import { modeLabel, viaLabel } from '../lib/modes';
import { COURSE_COLORS, courseColor, type CourseColor } from '../lib/palette';
import { qAttention, qCourses, qMaterialsPage, qRecentCalls, useCourse } from '../lib/query';
import { isDark, toggleAppearance } from '../lib/theme';
import { useChatGPTGuide } from './ChatGPTGuide';
import { Caret, createFold } from './page';
import { ChatGPTMark, Logo } from './TopBar';
import { Dot, IconButton, materialTone } from './ui';
import { VirtualList } from './VirtualList';

type CourseRow = TableModel<GetTable<typeof schema, 'course'>>;

const navClass = (active: boolean) =>
  `flex h-11 min-w-0 items-center gap-2.5 rounded-[9px] px-2.5 text-[15px] transition-colors md:h-[38px] ${active ? 'bg-hover text-fg' : 'text-fg hover:bg-soft'}`;

/** A lecture: /courses/<course>/materials/<material>. */
const MATERIAL_PATH = /^\/courses\/([^/]+)\/materials\/([^/]+)\/?$/;

/** What a course holds, under its name in the sidebar: the course page's tabs. */
export const COURSE_SECTIONS: { value: string; label: string; icon: Component<LucideProps> }[] = [
  { value: 'material', label: 'Material', icon: FileText },
  { value: 'documents', label: 'Documents', icon: PenLine },
  { value: 'sessions', label: 'Sessions', icon: AudioLines },
];

/** Text for a material that is not ready, as the sidebar lists it. */
export const attentionText = (m: { title: string; status: string }) =>
  m.status === 'failed' ? `Fix ${m.title}` : m.status === 'processing' ? `Processing ${m.title}` : `Waiting: ${m.title}`;

/**
 * The sidebar on the window's gray: the account and its actions, then what
 * needs attention, the workspace and every course with what it holds. On a
 * lecture it is the way back to the course and the course's other material.
 */
export function Sidebar(props: { open: boolean; onClose: () => void; onSearch: () => void; onFold: () => void }) {
  const db = useDb<typeof schema>();
  const auth = useAuth();
  const navigate = useNavigate();
  const location = useLocation();

  const uid = () => auth.userId();
  const courses = useQuery(() => (uid() ? qCourses(db, uid()!) : null));
  const attention = useQuery(() => (uid() ? qAttention(db, uid()!) : null));
  const recents = useQuery(() => (uid() ? qRecentCalls(db, uid()!) : null));

  // On a lecture the sidebar is the way back and the course's other material.
  const onMaterial = createMemo(() => MATERIAL_PATH.test(location.pathname));

  const [adding, setAdding] = createSignal(false);
  const [title, setTitle] = createSignal('');

  createEffect(() => {
    if (!props.open) return;
    const closeOnEscape = (event: KeyboardEvent) => {
      if (event.key === 'Escape') props.onClose();
    };
    document.addEventListener('keydown', closeOnEscape);
    onCleanup(() => document.removeEventListener('keydown', closeOnEscape));
  });

  // Failed first, then what is still running.
  const attentionItems = createMemo(() =>
    [...(attention.data() ?? [])].sort((a, b) => Number(b.status === 'failed') - Number(a.status === 'failed')),
  );

  const create = async (e: SubmitEvent) => {
    e.preventDefault();
    const t = title().trim();
    if (!uid() || !t) return;
    const colors = Object.keys(COURSE_COLORS) as CourseColor[];
    const id = newId('course');
    await db.create(id, { owner: uid()!, title: t, color: colors[(courses.data()?.length ?? 0) % colors.length], language: 'en' });
    setTitle('');
    setAdding(false);
    navigate(`/courses/${idKey(id)}`);
  };

  return (
    <>
      <Show when={props.open}>
        <button type="button" aria-label="Close navigation" tabindex="-1" class="fixed inset-0 z-20 bg-[var(--overlay)] md:hidden" onClick={props.onClose} />
      </Show>
      <aside
        id="app-navigation"
        class={`scroll-quiet fixed inset-y-0 left-0 z-30 flex w-[272px] max-w-[calc(100%-3rem)] shrink-0 flex-col overflow-y-auto overscroll-contain bg-canvas px-3 pb-6 pt-[max(0.75rem,env(safe-area-inset-top))] shadow-raised transition-[transform,visibility] md:visible md:static md:w-[268px] md:max-w-none md:translate-x-0 md:pl-1.5 md:pr-3 md:pt-1 md:shadow-none ${
          props.open ? 'visible translate-x-0' : 'invisible -translate-x-full'
        }`}
        aria-label="Navigation"
      >
        {/* On phones the sidebar is a drawer: folding it closes it. */}
        <Workspace onSearch={props.onSearch} onFold={() => (matchMedia('(min-width: 768px)').matches ? props.onFold() : props.onClose())} />

        <Show when={!onMaterial()} fallback={<MaterialNav />}>
          <Show when={attentionItems().length > 0}>
            <Group id="attention" title="Needs attention" count={attentionItems().length} initial={false}>
              <For each={attentionItems()}>
                {(m) => (
                  <A
                    href={`/courses/${idKey(m.course)}/materials/${idKey(m.id)}`}
                    class={navClass(false)}
                    title={m.status === 'failed' ? (m.error ?? undefined) : (m.status_detail ?? undefined)}
                  >
                    <Dot tone={materialTone(m.status)} class="mx-1.5" />
                    <span class="truncate">{attentionText(m)}</span>
                  </A>
                )}
              </For>
            </Group>
          </Show>

          <Group id="workspace" title="Workspace">
            <A href="/" class={navClass(location.pathname === '/')} end>
              <House size={19} stroke-width={1.6} class="shrink-0" /> Home
            </A>
            <A href="/documents" class={navClass(location.pathname === '/documents' || location.pathname.startsWith('/documents/'))}>
              <PenLine size={19} stroke-width={1.6} class="shrink-0" /> Documents
            </A>
            <A href="/settings" class={navClass(location.pathname === '/settings')}>
              <Settings2 size={19} stroke-width={1.6} class="shrink-0" /> Settings
            </A>
          </Group>

          <Group id="courses" title="Courses" forceOpen={adding()}>
            <For each={courses.data() ?? []}>{(c) => <CourseNav course={c} />}</For>
            <Show
              when={adding()}
              fallback={
                <button type="button" class={`${navClass(false)} w-full text-muted hover:text-fg`} onClick={() => setAdding(true)}>
                  <Plus size={19} stroke-width={1.6} class="shrink-0" /> New course
                </button>
              }
            >
              <form onSubmit={create} class="flex h-11 items-center gap-2.5 rounded-[9px] bg-surface px-2.5 shadow-card ring-1 ring-line md:h-[38px]">
                <Plus size={19} stroke-width={1.6} class="shrink-0 text-muted" />
                <input
                  class="min-w-0 flex-1 bg-transparent text-[16px] outline-none placeholder:text-faint md:text-[15px]"
                  placeholder="Course name"
                  value={title()}
                  onInput={(e) => setTitle(e.currentTarget.value)}
                  onKeyDown={(e) => e.key === 'Escape' && setAdding(false)}
                  onBlur={() => !title().trim() && setAdding(false)}
                  aria-label="Course name"
                  ref={(el) => queueMicrotask(() => el.focus())}
                />
              </form>
            </Show>
          </Group>

          <Show when={(recents.data() ?? []).length > 0}>
            <Group id="recents" title="Recent sessions" initial={false}>
              <For each={recents.data() ?? []}>
                {(call) => (
                  <A href={`/calls/${idKey(call.id)}`} class={navClass(location.pathname === `/calls/${idKey(call.id)}`)}>
                    <Dot tone="idle" class="mx-1.5" />
                    <span class="min-w-0 flex-1 truncate">
                      {modeLabel(call.mode)}: {call.material?.title ?? call.course?.title ?? 'Course'}
                      {viaLabel(call.assistant)}
                    </span>
                    <span class="shrink-0 text-[12px] tabular-nums text-faint">{shortWhen(call.started_at)}</span>
                  </A>
                )}
              </For>
            </Group>
          </Show>
        </Show>
      </aside>
    </>
  );
}

/** The account at the top: Oyl's name opens its menu, then search and a new course. */
function Workspace(props: { onSearch: () => void; onFold: () => void }) {
  const auth = useAuth();
  const guide = useChatGPTGuide();
  const [menu, setMenu] = createSignal(false);
  const item = 'flex h-11 w-full items-center gap-2.5 rounded-lg px-2.5 text-[14.5px] hover:bg-soft md:h-9';

  return (
    <div class="relative flex h-12 shrink-0 items-center md:h-11">
      <button
        type="button"
        onClick={() => setMenu(!menu())}
        class="flex h-11 min-w-0 items-center gap-2 rounded-[9px] pl-1.5 pr-2 text-[17px] font-medium tracking-tight transition-colors hover:bg-soft md:h-9"
        aria-label="Account menu"
        aria-haspopup="menu"
        aria-expanded={menu()}
      >
        <Logo class="h-[22px] w-[22px] rounded-md" />
        <span>Oyl</span>
        <ChevronDown size={15} stroke-width={1.9} class="shrink-0 text-muted" />
      </button>
      <div class="ml-auto flex shrink-0 items-center gap-1">
        <IconButton label="Search (⌘K)" size="sm" onClick={props.onSearch}>
          <Search size={17} stroke-width={1.75} />
        </IconButton>
        <button
          type="button"
          class="grid h-11 w-11 place-items-center rounded-[9px] border border-line bg-surface text-fg shadow-card transition-colors hover:bg-soft md:h-[34px] md:w-[34px]"
          aria-label="Hide sidebar"
          title="Hide sidebar (⌘B)"
          aria-controls="app-navigation"
          onClick={props.onFold}
        >
          <PanelLeftClose size={17} stroke-width={1.75} />
        </button>
      </div>

      <Show when={menu()}>
        <div class="fixed inset-0 z-40" onClick={() => setMenu(false)} />
        <div role="menu" class="absolute left-0 top-full z-50 mt-1 w-64 rounded-xl border border-line bg-raised p-1.5 shadow-raised" onKeyDown={(e) => e.key === 'Escape' && setMenu(false)}>
          <div class="mb-1 border-b border-line px-2.5 pb-2.5 pt-1.5">
            <p class="truncate text-[14px] font-medium">{auth.user()?.name ?? 'Account'}</p>
            <p class="truncate text-[13px] text-muted">{auth.user()?.email}</p>
          </div>
          {/* The ChatGPT guide: to connect, or once connected, how to study there. */}
          <button
            type="button"
            role="menuitem"
            class={item}
            onClick={() => {
              setMenu(false);
              guide.open();
            }}
          >
            <ChatGPTMark size={16} class="text-muted" /> {guide.connected() ? 'How to study in ChatGPT' : 'Connect ChatGPT'}
          </button>
          <A href="/settings" role="menuitem" class={item} onClick={() => setMenu(false)}>
            <Settings2 size={16} stroke-width={1.75} class="text-muted" /> Settings
          </A>
          {/* Light and dark, like the desktop app's toggle: flips what is on screen. */}
          <button type="button" role="menuitem" class={item} onClick={toggleAppearance}>
            <Show when={isDark()} fallback={<Moon size={16} stroke-width={1.75} class="text-muted" />}>
              <Sun size={16} stroke-width={1.75} class="text-muted" />
            </Show>
            {isDark() ? 'Light appearance' : 'Dark appearance'}
          </button>
          <button type="button" role="menuitem" class={item} onClick={() => auth.signOut()}>
            <LogOut size={16} stroke-width={1.75} class="text-muted" /> Sign out
          </button>
        </div>
      </Show>
    </div>
  );
}

/** A folding group of the sidebar: its name in gray with a caret, then its rows. */
function Group(props: { id: string; title: string; count?: number; initial?: boolean; forceOpen?: boolean; children: JSX.Element }) {
  const [folded, toggle] = createFold(`side-${props.id}`, props.initial ?? true);
  const open = () => folded() || !!props.forceOpen;
  return (
    <div class="mt-5">
      <button
        type="button"
        class="flex h-10 items-center gap-1.5 rounded-lg px-2.5 text-[15px] font-medium text-muted transition-colors hover:text-fg md:h-8"
        aria-expanded={open()}
        onClick={toggle}
      >
        {props.title}
        <Show when={props.count}>
          <span class="ml-0.5 grid h-[18px] min-w-[18px] place-items-center rounded-full bg-hover px-1.5 text-[11px] tabular-nums">{props.count}</span>
        </Show>
        <Caret open={open()} class="ml-0.5" />
      </button>
      <Show when={open()}>
        <nav class="mt-1 space-y-0.5">{props.children}</nav>
      </Show>
    </div>
  );
}

/** A course in the sidebar, and once unfolded what it holds. The course on screen unfolds by itself. */
function CourseNav(props: { course: CourseRow }) {
  const location = useLocation();
  const key = () => idKey(props.course.id);
  const onPage = () => location.pathname === `/courses/${key()}`;
  const inside = () => location.pathname === `/courses/${key()}` || location.pathname.startsWith(`/courses/${key()}/`);
  const [unfolded, setUnfolded] = createSignal<boolean>();
  const open = () => unfolded() ?? inside();
  const tab = () => new URLSearchParams(location.search).get('tab') ?? 'overview';

  return (
    <div>
      <div class={`group flex h-11 min-w-0 items-center rounded-[9px] transition-colors md:h-[38px] ${onPage() && tab() === 'overview' && !open() ? 'bg-hover' : 'hover:bg-soft'}`}>
        <A href={`/courses/${key()}`} class="flex h-full min-w-0 flex-1 items-center gap-2.5 pl-2.5 text-[15px]">
          <Folder
            size={19}
            stroke-width={1.6}
            class="shrink-0"
            style={{ color: courseColor(props.course.color) }}
            fill={courseColor(props.course.color)}
            fill-opacity="0.16"
          />
          <span class="truncate">{props.course.title}</span>
        </A>
        <button
          type="button"
          class="grid h-full w-9 shrink-0 place-items-center rounded-r-[9px] text-faint transition-opacity hover:text-fg focus-visible:opacity-100 md:opacity-0 md:group-hover:opacity-100 md:aria-expanded:opacity-100"
          aria-label={`${open() ? 'Fold' : 'Unfold'} ${props.course.title}`}
          aria-expanded={open()}
          onClick={() => setUnfolded(!open())}
        >
          <Caret open={open()} />
        </button>
      </div>
      <Show when={open()}>
        <div class="mb-1.5 ml-[19px] mt-0.5 space-y-0.5 border-l border-line pl-2">
          <A
            href={`/courses/${key()}`}
            class={`flex h-10 items-center gap-2.5 rounded-lg px-2.5 text-[14px] transition-colors md:h-8 ${
              onPage() && tab() === 'overview' ? 'bg-hover text-fg' : 'text-muted hover:bg-soft hover:text-fg'
            }`}
          >
            <LayoutGrid size={16} stroke-width={1.6} class="shrink-0" /> Overview
          </A>
          <For each={COURSE_SECTIONS}>
            {(s) => (
              <A
                href={`/courses/${key()}?tab=${s.value}`}
                class={`flex h-10 items-center gap-2.5 rounded-lg px-2.5 text-[14px] transition-colors md:h-8 ${
                  onPage() && tab() === s.value ? 'bg-hover text-fg' : 'text-muted hover:bg-soft hover:text-fg'
                }`}
              >
                <s.icon size={16} stroke-width={1.6} class="shrink-0" /> {s.label}
              </A>
            )}
          </For>
        </div>
      </Show>
    </div>
  );
}

/** Today's sessions by time, older ones by day. */
const shortWhen = (v: unknown) => {
  const d = new Date(String(v ?? ''));
  if (Number.isNaN(d.getTime())) return '';
  return d.toDateString() === new Date().toDateString()
    ? d.toLocaleTimeString(undefined, { hour: '2-digit', minute: '2-digit' })
    : d.toLocaleDateString(undefined, { month: 'short', day: 'numeric' });
};

/** The sidebar on a lecture: back to the course, then all of its material. */
function MaterialNav() {
  const db = useDb<typeof schema>();
  const auth = useAuth();
  const location = useLocation();
  const keys = () => location.pathname.match(MATERIAL_PATH);
  const courseKey = createMemo(() => keys()?.[1] ?? '');
  const materialKey = () => keys()?.[2] ?? '';
  const course = useCourse(db, auth.userId, () => (courseKey() ? `course:${courseKey()}` : null));

  return (
    <div class="flex min-h-0 flex-1 flex-col">
      <nav class="mt-4 space-y-0.5">
        <A href={courseKey() ? `/courses/${courseKey()}` : '/'} class={navClass(false)}>
          <ArrowLeft size={19} stroke-width={1.6} class="shrink-0 text-muted" />
          <span class="truncate">{course.data()?.title ?? 'Back'}</span>
        </A>
      </nav>

      <section class="mt-5 flex min-h-0 flex-1 flex-col" aria-labelledby="material-nav-title">
        <h2 id="material-nav-title" class="flex h-8 items-center px-2.5 text-[15px] font-medium text-muted">
          Lecture material
        </h2>
        {/* Windowed and virtualized, like the course page's list. */}
        <Show when={courseKey()} keyed>
          {(key) => (
            <VirtualList
              class="scroll-quiet min-h-0 flex-1"
              aria-label="Lecture material"
              window={(page, size) => useQuery(() => qMaterialsPage(db, `course:${key}`, page, size), { deregisterOnCleanup: true })}
              estimateSize={38}
              key={(m) => m.id}
              empty={<p class="px-2.5 py-2 text-[14px] text-faint">No material yet</p>}
            >
              {(m) => (
                <div class="pb-0.5">
                  <A
                    href={`/courses/${key}/materials/${idKey(m().id)}`}
                    class={`flex h-9 items-center gap-2.5 rounded-lg px-2.5 text-[14px] transition-colors ${
                      materialKey() === idKey(m().id) ? 'bg-hover text-fg' : 'text-muted hover:bg-soft hover:text-fg'
                    }`}
                    aria-current={materialKey() === idKey(m().id) ? 'page' : undefined}
                  >
                    {m().kind === 'pdf' ? (
                      <FileType2 size={16} stroke-width={1.6} class="shrink-0" />
                    ) : (
                      <FileText size={16} stroke-width={1.6} class="shrink-0" />
                    )}
                    <span class="min-w-0 flex-1 truncate">{m().title}</span>
                    <Show when={m().status !== 'ready'}>
                      <Dot tone={materialTone(m().status)} />
                    </Show>
                  </A>
                </div>
              )}
            </VirtualList>
          )}
        </Show>
      </section>
    </div>
  );
}
