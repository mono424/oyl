import { createEffect, createMemo, createSignal, For, type JSX, onCleanup, Show } from 'solid-js';
import { useDb, useQuery } from '@spooky-sync/client-solid';
import { Globe, PanelLeftClose, PanelLeftOpen } from 'lucide-solid';
import type { schema } from '../schema.gen';
import { useAuth } from '../lib/auth';
import { idKey, idString } from '../lib/ids';
import { qCourseCalls, qDocuments, qMaterials, qSiteList } from '../lib/query';
import { formatDate } from './ui';
import { type CardItem, callCard, documentCard, materialCard } from './cards';
import { ItemCard } from './CardBand';
import { createFold } from './page';
import { documentLook } from './DocumentList';

/*
 * A course lecture by lecture: its weeks newest first, each on a band, and a
 * rail of weeks and lectures beside them on wide screens. A lecture (any
 * material) leads a row of pages with what belongs to it, the documents
 * started from it (`paper_sync.source`) and the sessions that studied it
 * (`call.material`). Lectures with nothing yet share one row, and what
 * belongs to no material closes its week.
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

/** "Dec 1 to 7", or "This week" and "Last week" for the two latest. */
function weekLabel(start: number): string {
  const now = weekStart(Date.now());
  if (start === now) return 'This week';
  if (start === now - 7 * DAY) return 'Last week';
  return `${formatDate(start)} to ${formatDate(start + 6 * DAY)}`;
}

const MONTHS = ['jan', 'feb', 'mar', 'apr', 'may', 'jun', 'jul', 'aug', 'sep', 'oct', 'nov', 'dec'];
const DATE_RE = new RegExp(
  `\\b(?:(${MONTHS.join('|')})[a-z]*\\.?\\s+(\\d{1,2})(?:st|nd|rd|th)?,?\\s+(\\d{4})|(\\d{1,2})\\.?\\s+(${MONTHS.join('|')})[a-z]*\\.?,?\\s+(\\d{4})|(\\d{4})-(\\d{2})-(\\d{2}))\\b`,
  'i',
);

/**
 * When a lecture was given. A source imports a whole semester at once, so
 * the day it was added says little: the first full date on its title page
 * ("December 3, 2026", "3 Dec 2026", "2026-12-03") wins when it is plausible,
 * at most a year before it was added and not after.
 */
function lectureTime(title: string, content: string, added: number): number {
  const m = DATE_RE.exec(`${title}\n${content.slice(0, 1500)}`);
  if (!m) return added;
  const [month, day, year] = m[1]
    ? [MONTHS.indexOf(m[1].slice(0, 3).toLowerCase()), +m[2], +m[3]]
    : m[5]
      ? [MONTHS.indexOf(m[5].slice(0, 3).toLowerCase()), +m[4], +m[6]]
      : [+m[8] - 1, +m[9], +m[7]];
  const t = new Date(year, month, day, 12).getTime();
  return Number.isFinite(t) && day >= 1 && day <= 31 && t <= added + DAY && t >= added - 366 * DAY ? t : added;
}

const sizeLabel = (bytes: number) => (bytes < 1024 * 1024 ? `${Math.max(1, Math.round(bytes / 1024))} KB` : `${(bytes / 1024 / 1024).toFixed(1)} MB`);

/** Names in reading order: "Lecture 2" before "Lecture 10". */
const names = new Intl.Collator(undefined, { numeric: true, sensitivity: 'base' });

type Lecture = { key: string; card: CardItem; title: string; line: string; related: CardItem[] };
type Week = { start: number; number: number; lectures: Lecture[]; quiet: Lecture[]; loose: CardItem[] };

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
      const at = lectureTime(m.title, m.content ?? '', time(m.created_at));
      const state =
        m.status === 'failed'
          ? 'Needs a fix'
          : m.status !== 'ready'
            ? 'Processing'
            : m.chunk_count > 0
              ? (m.learned_through ?? -1) < 0
                ? 'Not started'
                : `Reached ${m.learned_through + 1} of ${m.chunk_count} sections`
              : null;
      const key = idString(m.id);
      lectures.set(key, {
        key,
        card: { ...materialCard(m, `Lecture · ${formatDate(at)}`), at },
        title: m.title,
        line: [formatDate(at), m.page_count ? `${m.page_count} pages` : null, state].filter(Boolean).join(' · '),
        related: [],
      });
    }

    const loose: CardItem[] = [];
    for (const d of allDocs.data() ?? []) {
      if (d.deleted_at || idString(d.course) !== props.courseId) continue;
      const card = { ...documentCard(d, `${documentLook(d).label} · ${formatDate(d.updated_at)}`), at: time(d.created_at) };
      const home = d.source ? lectures.get(idString(d.source)) : undefined;
      (home ? home.related : loose).push(card);
    }
    for (const c of calls.data() ?? []) {
      const card = callCard(c, 'Whole course', `Session · ${formatDate(c.started_at)}`);
      const home = c.material ? lectures.get(idString(c.material.id)) : undefined;
      (home ? home.related : loose).push(card);
    }
    for (const s of sites.data() ?? []) {
      loose.push({
        key: idString(s.id),
        at: time(s.created_at),
        href: `/courses/${props.courseKey}/sites/${idKey(s.id)}`,
        icon: <Globe size={21} stroke-width={1.6} />,
        title: s.title,
        meta: `Site · ${formatDate(s.created_at)}`,
        blocks: [{ kind: 'p', text: s.status === 'ready' ? `${s.file_count} ${s.file_count === 1 ? 'file' : 'files'} · ${sizeLabel(s.size)}` : 'Uploading' }],
      });
    }

    const byWeek = new Map<number, Week>();
    const weekOf = (at: number) => {
      const start = weekStart(at);
      let w = byWeek.get(start);
      if (!w) byWeek.set(start, (w = { start, number: 0, lectures: [], quiet: [], loose: [] }));
      return w;
    };
    const newest = (a: { at: number }, b: { at: number }) => b.at - a.at;
    // Newest first; on the same day the later lecture by name ("Lecture 26" before "Lecture 25").
    const lectureOrder = (a: Lecture, b: Lecture) => b.card.at - a.card.at || names.compare(b.title, a.title);
    for (const l of lectures.values()) {
      const w = weekOf(l.card.at);
      l.related.sort(newest);
      (l.related.length ? w.lectures : w.quiet).push(l);
    }
    for (const r of loose) weekOf(r.at).loose.push(r);

    const list = [...byWeek.values()].sort((a, b) => b.start - a.start);
    const first = list.at(-1)?.start ?? 0;
    for (const w of list) {
      w.number = Math.round((w.start - first) / (7 * DAY)) + 1;
      w.lectures.sort(lectureOrder);
      w.quiet.sort(lectureOrder);
      w.loose.sort(newest);
    }
    return list;
  });

  const settled = () => materials.isSettled() && calls.isSettled() && sites.isSettled() && !allDocs.isLoading();

  // The rail marks the week at the top of the page and jumps to a week or a lecture.
  const anchors = new Map<string, HTMLElement>();
  const anchor = (id: string) => (el: HTMLElement) => {
    anchors.set(id, el);
    onCleanup(() => anchors.delete(id));
  };
  const jump = (id: string) => anchors.get(id)?.scrollIntoView({ behavior: 'smooth', block: 'start' });
  const [current, setCurrent] = createSignal<number | null>(null);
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
    queueMicrotask(() => anchors.forEach((el) => el.dataset.week && io.observe(el)));
    onCleanup(() => io.disconnect());
  });
  const active = () => current() ?? weeks()[0]?.start;
  // The rail folds away (remembered on this device); the pages then take its room, four to a row.
  const [railOpen, toggleRail] = createFold('course-rail');

  return (
    <Show when={weeks().length > 0} fallback={<Show when={settled()}>{props.empty}</Show>}>
      <div class="mt-10 mb-4 max-lg:hidden">
        <button
          type="button"
          class="-ml-2.5 inline-flex h-8 items-center gap-2 rounded-lg px-2.5 text-[13.5px] text-muted transition-colors hover:bg-soft hover:text-fg"
          aria-expanded={railOpen()}
          aria-controls="course-rail"
          onClick={toggleRail}
        >
          <Show when={railOpen()} fallback={<PanelLeftOpen size={16} stroke-width={1.75} aria-hidden="true" />}>
            <PanelLeftClose size={16} stroke-width={1.75} aria-hidden="true" />
          </Show>
          {railOpen() ? 'Hide weeks' : 'Show weeks'}
        </button>
      </div>
      <div class="course-timeline max-lg:mt-10" data-rail={railOpen() ? 'open' : 'closed'}>
        <nav id="course-rail" aria-label="Weeks and lectures" class="course-rail max-lg:hidden" inert={!railOpen()}>
          <ul class="sticky top-4 max-h-[calc(100vh-8rem)] w-[190px] overflow-y-auto pb-4 [scrollbar-width:none]">
            <For each={weeks()}>
              {(w) => (
                <li class="mb-1">
                  <button
                    type="button"
                    class={`flex h-8 w-full items-center rounded-lg px-2.5 text-left text-[13.5px] transition-colors hover:bg-soft hover:text-fg ${
                      active() === w.start ? 'bg-soft font-medium text-fg' : 'text-muted'
                    }`}
                    onClick={() => jump(`week:${w.start}`)}
                  >
                    Week {w.number} · {formatDate(w.start)}
                  </button>
                  <Show when={active() === w.start}>
                    <ul class="mb-2 ml-2.5 mt-0.5 border-l border-line pl-2">
                      <For each={[...w.lectures, ...w.quiet]}>
                        {(l) => (
                          <li>
                            <button
                              type="button"
                              class="block w-full truncate rounded-md px-2 py-1 text-left text-[12.5px] text-muted transition-colors hover:bg-soft hover:text-fg"
                              title={l.title}
                              onClick={() => jump(l.related.length ? l.key : `week:${w.start}`)}
                            >
                              {l.title}
                            </button>
                          </li>
                        )}
                      </For>
                    </ul>
                  </Show>
                </li>
              )}
            </For>
          </ul>
        </nav>

        <div class="min-w-0">
          <For each={weeks()}>
            {(w) => (
              <section ref={anchor(`week:${w.start}`)} data-week={w.start} aria-label={`Week ${w.number}`} class="scroll-mt-6 [&+section]:mt-10">
                <h2 class="mb-3 text-[12.5px] font-medium uppercase tracking-[0.08em] text-faint">
                  Week {w.number} · {weekLabel(w.start)}
                </h2>
                <div class="week-band">
                  <For each={w.lectures}>
                    {(l) => <Row ref={anchor(l.key)} title={l.title} line={l.line} items={[l.card, ...l.related]} wide={!railOpen()} />}
                  </For>
                  <Show when={w.quiet.length > 0}>
                    <Row
                      title={w.lectures.length ? 'Nothing yet' : 'Lectures'}
                      line="Not studied or written about yet"
                      items={w.quiet.map((l) => l.card)}
                      quiet={w.lectures.length > 0}
                      wide={!railOpen()}
                    />
                  </Show>
                  <Show when={w.loose.length > 0}>
                    <Row title="Also this week" items={w.loose} quiet wide={!railOpen()} />
                  </Show>
                </div>
              </section>
            )}
          </For>
        </div>
      </div>
    </Show>
  );
}

/** One lecture's row of pages under a thin heading; rows after the first get a hairline. */
function Row(props: { ref?: (el: HTMLElement) => void; title: string; line?: string; items: CardItem[]; quiet?: boolean; wide?: boolean }) {
  return (
    <div ref={props.ref} class="scroll-mt-6 pb-7 [&+div]:border-t [&+div]:border-line [&+div]:pt-6 sm:pb-8">
      <div class="mb-4 flex min-w-0 flex-wrap items-baseline gap-x-2.5 gap-y-0.5 sm:mb-5">
        <h3 class={`min-w-0 text-[17px] font-medium tracking-[-0.01em] ${props.quiet ? 'text-muted' : ''}`}>{props.title}</h3>
        <Show when={props.line}>
          <span class="text-[13px] text-faint">{props.line}</span>
        </Show>
      </div>
      <div class={`grid grid-cols-2 gap-4 sm:gap-5 lg:gap-[22px] ${props.wide ? 'lg:grid-cols-4' : 'lg:grid-cols-3'}`}>
        <For each={props.items}>{(item) => <ItemCard item={item} />}</For>
      </div>
    </div>
  );
}
