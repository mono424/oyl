import { A } from '@solidjs/router';
import { createEffect, createMemo, createSignal, For, type JSX, onCleanup, Show } from 'solid-js';
import { useDb, useQuery } from '@spooky-sync/client-solid';
import { FileCode2, FileText, Globe } from 'lucide-solid';
import type { schema } from '../schema.gen';
import { useAuth } from '../lib/auth';
import { excerpt } from '../lib/excerpt';
import { idKey } from '../lib/ids';
import { kindColor } from '../lib/palette';
import { modeLabel } from '../lib/modes';
import { qCourseCalls, qDocuments, qMaterials, qSiteList } from '../lib/query';
import { formatDate } from './ui';
import { modeIcon } from './cards';
import { documentLook, documentPath } from './DocumentList';

/*
 * A course lecture by lecture: its weeks newest first, each lecture (any
 * material) as a small page with what belongs to it beside it, the documents
 * started from it (`paper_sync.source`) and the sessions that studied it
 * (`call.material`). What belongs to no material sits under its own week.
 */

const time = (v: unknown) => (v instanceof Date ? v : new Date(String(v ?? ''))).getTime() || 0;
const DAY = 86_400_000;

/** Monday 00:00 of the week `t` falls in, local time. */
function weekStart(t: number): number {
  const d = new Date(t);
  d.setHours(0, 0, 0, 0);
  d.setDate(d.getDate() - ((d.getDay() + 6) % 7));
  return d.getTime();
}

type Related = { key: string; at: number; href: string; icon: JSX.Element; label: string; tag: string };
type Lecture = { key: string; at: number; href: string; kind: string; title: string; content: string; status: string; pages?: number | null; progress?: string; related: Related[] };
type Week = { start: number; number: number; lectures: Lecture[]; loose: Related[] };

export function CourseTimeline(props: { courseId: string; courseKey: string; empty: JSX.Element }) {
  const db = useDb<typeof schema>();
  const auth = useAuth();
  const materials = useQuery(() => qMaterials(db, props.courseId));
  const allDocs = useQuery(() => (auth.userId() ? qDocuments(db, auth.userId()!) : null));
  const calls = useQuery(() => qCourseCalls(db, props.courseId));
  const sites = useQuery(() => qSiteList(db, props.courseId));

  const weeks = createMemo<Week[]>(() => {
    const lectures = new Map<string, Lecture>();
    for (const m of materials.data() ?? []) {
      const ready = m.status === 'ready' && m.chunk_count > 0;
      lectures.set(String(m.id), {
        key: String(m.id),
        at: time(m.created_at),
        href: `/courses/${props.courseKey}/materials/${idKey(m.id)}`,
        kind: m.kind,
        title: m.title,
        content: m.content ?? '',
        status: m.status,
        pages: m.page_count,
        progress: ready ? ((m.learned_through ?? -1) < 0 ? 'Not started' : `Reached ${m.learned_through + 1} of ${m.chunk_count} sections`) : undefined,
        related: [],
      });
    }

    const loose: Related[] = [];
    for (const d of allDocs.data() ?? []) {
      if (d.deleted_at || String(d.course ?? '') !== props.courseId) continue;
      const look = documentLook(d);
      const item: Related = {
        key: String(d.id),
        at: time(d.created_at),
        href: documentPath(d.id),
        icon: <look.icon size={17} stroke-width={1.6} style={{ color: look.color }} />,
        label: d.name,
        tag: look.label === 'Homework' ? 'Homework' : 'Document',
      };
      const home = d.source ? lectures.get(String(d.source)) : undefined;
      (home ? home.related : loose).push(item);
    }
    for (const c of calls.data() ?? []) {
      const item: Related = {
        key: String(c.id),
        at: time(c.started_at),
        href: `/calls/${idKey(c.id)}`,
        icon: <span style={{ color: kindColor('session') }}>{modeIcon(c.mode, { size: 17, 'stroke-width': 1.6 })}</span>,
        label: c.material ? modeLabel(c.mode) : `${modeLabel(c.mode)}: Whole course`,
        tag: 'Session',
      };
      const home = c.material ? lectures.get(String(c.material.id)) : undefined;
      (home ? home.related : loose).push(item);
    }
    for (const s of sites.data() ?? []) {
      loose.push({
        key: String(s.id),
        at: time(s.created_at),
        href: `/courses/${props.courseKey}/sites/${idKey(s.id)}`,
        icon: <Globe size={17} stroke-width={1.6} style={{ color: kindColor('site') }} />,
        label: s.title,
        tag: 'Site',
      });
    }

    const byWeek = new Map<number, Week>();
    const weekOf = (at: number) => {
      const start = weekStart(at);
      let w = byWeek.get(start);
      if (!w) byWeek.set(start, (w = { start, number: 0, lectures: [], loose: [] }));
      return w;
    };
    const newest = (a: { at: number }, b: { at: number }) => b.at - a.at;
    for (const l of lectures.values()) {
      l.related.sort(newest);
      weekOf(l.at).lectures.push(l);
    }
    for (const r of loose) weekOf(r.at).loose.push(r);

    const list = [...byWeek.values()].sort((a, b) => b.start - a.start);
    const first = list.at(-1)?.start ?? 0;
    for (const w of list) {
      w.number = Math.round((w.start - first) / (7 * DAY)) + 1;
      w.lectures.sort(newest);
      w.loose.sort(newest);
    }
    return list;
  });

  const settled = () => materials.isSettled() && calls.isSettled() && sites.isSettled() && !allDocs.isLoading();

  // The rail marks the week at the top of the page.
  const [current, setCurrent] = createSignal<number | null>(null);
  const sections = new Map<number, HTMLElement>();
  createEffect(() => {
    weeks();
    const seen = new Set<number>();
    const io = new IntersectionObserver(
      (entries) => {
        for (const e of entries) {
          const start = Number((e.target as HTMLElement).dataset.week);
          if (e.isIntersecting) seen.add(start);
          else seen.delete(start);
        }
        if (seen.size) setCurrent(Math.max(...seen));
      },
      { rootMargin: '0px 0px -60% 0px' },
    );
    queueMicrotask(() => sections.forEach((el) => io.observe(el)));
    onCleanup(() => io.disconnect());
  });

  return (
    <Show when={weeks().length > 0} fallback={<Show when={settled()}>{props.empty}</Show>}>
      <div class="mt-10 grid gap-9 lg:grid-cols-[180px_minmax(0,1fr)]">
        <nav aria-label="Weeks" class="max-lg:hidden">
          <ul class="sticky top-4 max-h-[calc(100vh-8rem)] space-y-0.5 overflow-y-auto text-[13.5px] [scrollbar-width:none]">
            <For each={weeks()}>
              {(w) => (
                <li>
                  <button
                    type="button"
                    class={`flex h-8 w-full items-center rounded-lg px-2.5 text-left transition-colors hover:bg-soft hover:text-fg ${
                      (current() ?? weeks()[0]?.start) === w.start ? 'bg-soft text-fg' : 'text-muted'
                    }`}
                    onClick={() => sections.get(w.start)?.scrollIntoView({ behavior: 'smooth', block: 'start' })}
                  >
                    Week {w.number} · {formatDate(w.start)}
                  </button>
                </li>
              )}
            </For>
          </ul>
        </nav>

        <div class="min-w-0">
          <For each={weeks()}>
            {(w) => (
              <section
                ref={(el) => {
                  sections.set(w.start, el);
                  onCleanup(() => sections.delete(w.start));
                }}
                data-week={w.start}
                aria-label={`Week ${w.number}`}
                class="scroll-mt-6 border-b border-line pb-7 pt-1 last:border-0 [&+section]:mt-7"
              >
                <h2 class="mb-4 text-[12px] font-medium uppercase tracking-[0.08em] text-faint">
                  Week {w.number} · {weekLabel(w.start)}
                </h2>
                <For each={w.lectures}>{(l) => <LectureRow lecture={l} />}</For>
                <Show when={w.loose.length > 0}>
                  <ul class={w.lectures.length ? 'mt-1' : ''}>
                    <For each={w.loose}>{(r) => <RelatedRow item={r} />}</For>
                  </ul>
                </Show>
              </section>
            )}
          </For>
        </div>
      </div>
    </Show>
  );
}

/** "Dec 1 to 7", or "This week" and "Last week" for the two latest. */
function weekLabel(start: number): string {
  const now = weekStart(Date.now());
  if (start === now) return 'This week';
  if (start === now - 7 * DAY) return 'Last week';
  return `${formatDate(start)} to ${formatDate(start + 6 * DAY)}`;
}

function LectureRow(props: { lecture: Lecture }) {
  const l = () => props.lecture;
  const blocks = createMemo(() => excerpt(l().content, l().kind === 'tex' ? 'tex' : 'markdown').slice(0, 3));
  const Icon = () => (l().kind === 'tex' ? <FileCode2 size={15} stroke-width={1.6} /> : <FileText size={15} stroke-width={1.6} />);
  const state = () => (l().status === 'failed' ? 'Needs a fix' : l().status !== 'ready' ? 'Processing' : null);
  return (
    <div class="mb-6 grid grid-cols-[88px_minmax(0,1fr)] items-start gap-4 sm:grid-cols-[124px_minmax(0,1fr)] sm:gap-6">
      <A href={l().href} class="doc-page doc-page-sm block px-3 pt-3" aria-label={l().title} tabindex="-1">
        <span class="flex" style={{ color: kindColor(l().kind) }}>
          <Icon />
        </span>
        <p class="mt-2 line-clamp-3 pr-2 text-[11px] font-medium leading-tight">{l().title}</p>
        <div class="doc-fade mt-2 break-words text-[8px] leading-normal text-sheet-muted max-sm:hidden">
          <For each={blocks()}>{(b) => (b.kind === 'h' || b.kind === 'h2' ? <h4>{b.text}</h4> : <p>{b.text ?? b.items?.join(' · ')}</p>)}</For>
        </div>
      </A>
      <div class="min-w-0">
        <A href={l().href} class="block break-words text-[18px] font-medium leading-snug tracking-[-0.015em] hover:underline hover:decoration-line-strong hover:underline-offset-4">
          {l().title}
        </A>
        <p class="mt-1 text-[13px] text-faint">
          {[formatDate(l().at), l().pages ? `${l().pages} pages` : null, state() ?? l().progress].filter(Boolean).join(' · ')}
        </p>
        <Show
          when={l().related.length > 0}
          fallback={<p class="mt-3 text-[13.5px] text-faint">Nothing yet. Study it in ChatGPT, or open it to take notes or answer it.</p>}
        >
          <ul class="mt-2.5">
            <For each={l().related}>{(r) => <RelatedRow item={r} />}</For>
          </ul>
        </Show>
      </div>
    </div>
  );
}

function RelatedRow(props: { item: Related }) {
  return (
    <li>
      <A href={props.item.href} class="-ml-2 flex h-11 min-w-0 items-center gap-2.5 rounded-lg px-2 text-[15px] transition-colors hover:bg-soft md:h-9">
        <span class="flex shrink-0">{props.item.icon}</span>
        <span class="min-w-0 truncate">{props.item.label}</span>
        <span class="shrink-0 rounded-full bg-soft px-2 py-0.5 text-[11.5px] text-muted max-sm:hidden">{props.item.tag}</span>
        <span class="ml-auto shrink-0 pl-3 text-[12.5px] text-faint">{formatDate(props.item.at)}</span>
      </A>
    </li>
  );
}
