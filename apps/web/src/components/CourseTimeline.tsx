import { createMemo, For, type JSX, Show } from 'solid-js';
import { useDb, useQuery } from '@spooky-sync/client-solid';
import { Globe } from 'lucide-solid';
import type { schema } from '../schema.gen';
import { useAuth } from '../lib/auth';
import { idKey } from '../lib/ids';
import { kindColor } from '../lib/palette';
import { qCourseCalls, qDocuments, qMaterials, qSiteList } from '../lib/query';
import { formatDate } from './ui';
import { type CardItem, callCard, documentCard, materialCard } from './cards';
import { ItemCard } from './CardBand';
import { documentLook } from './DocumentList';

/*
 * A course lecture by lecture: its weeks newest first, each on a band. A
 * lecture (any material) leads a row of pages with what belongs to it, the
 * documents started from it (`paper_sync.source`) and the sessions that
 * studied it (`call.material`). Lectures with nothing yet share one row, and
 * what belongs to no material closes its week.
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

const sizeLabel = (bytes: number) => (bytes < 1024 * 1024 ? `${Math.max(1, Math.round(bytes / 1024))} KB` : `${(bytes / 1024 / 1024).toFixed(1)} MB`);

type Lecture = { card: CardItem; title: string; line: string; related: CardItem[] };
type Week = { start: number; number: number; lectures: Lecture[]; quiet: CardItem[]; loose: CardItem[] };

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
      const card = { ...materialCard(m, `Lecture · ${formatDate(m.created_at)}`), large: true, frame: kindColor(m.kind) };
      lectures.set(String(m.id), {
        card,
        title: m.title,
        line: [formatDate(m.created_at), m.page_count ? `${m.page_count} pages` : null, state].filter(Boolean).join(' · '),
        related: [],
      });
    }

    const loose: CardItem[] = [];
    for (const d of allDocs.data() ?? []) {
      if (d.deleted_at || String(d.course ?? '') !== props.courseId) continue;
      const card = { ...documentCard(d, `${documentLook(d).label} · ${formatDate(d.updated_at)}`), at: time(d.created_at), large: true };
      const home = d.source ? lectures.get(String(d.source)) : undefined;
      (home ? home.related : loose).push(card);
    }
    for (const c of calls.data() ?? []) {
      const card = { ...callCard(c, 'Whole course', `Session · ${formatDate(c.started_at)}`), large: true };
      const home = c.material ? lectures.get(String(c.material.id)) : undefined;
      (home ? home.related : loose).push(card);
    }
    for (const s of sites.data() ?? []) {
      loose.push({
        key: String(s.id),
        at: time(s.created_at),
        href: `/courses/${props.courseKey}/sites/${idKey(s.id)}`,
        icon: <Globe size={21} stroke-width={1.6} />,
        title: s.title,
        meta: `Site · ${formatDate(s.created_at)}`,
        blocks: [{ kind: 'p', text: s.status === 'ready' ? `${s.file_count} ${s.file_count === 1 ? 'file' : 'files'} · ${sizeLabel(s.size)}` : 'Uploading' }],
        large: true,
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
    for (const l of lectures.values()) {
      const w = weekOf(l.card.at);
      if (l.related.length) {
        l.related.sort(newest);
        w.lectures.push(l);
      } else w.quiet.push(l.card);
    }
    for (const r of loose) weekOf(r.at).loose.push(r);

    const list = [...byWeek.values()].sort((a, b) => b.start - a.start);
    const first = list.at(-1)?.start ?? 0;
    for (const w of list) {
      w.number = Math.round((w.start - first) / (7 * DAY)) + 1;
      w.lectures.sort((a, b) => b.card.at - a.card.at);
      w.quiet.sort(newest);
      w.loose.sort(newest);
    }
    return list;
  });

  const settled = () => materials.isSettled() && calls.isSettled() && sites.isSettled() && !allDocs.isLoading();

  return (
    <Show when={weeks().length > 0} fallback={<Show when={settled()}>{props.empty}</Show>}>
      <div class="mt-10">
        <For each={weeks()}>
          {(w) => (
            <section aria-label={`Week ${w.number}`} class="[&+section]:mt-10">
              <h2 class="mb-3 text-[12.5px] font-medium uppercase tracking-[0.08em] text-faint">
                Week {w.number} · {weekLabel(w.start)}
              </h2>
              <div class="week-band">
                <For each={w.lectures}>{(l) => <Row title={l.title} line={l.line} items={[l.card, ...l.related]} />}</For>
                <Show when={w.quiet.length > 0}>
                  <Row title={w.lectures.length ? 'Nothing yet' : 'Lectures'} line="Not opened or studied yet" items={w.quiet} quiet={w.lectures.length > 0} />
                </Show>
                <Show when={w.loose.length > 0}>
                  <Row title="Also this week" items={w.loose} quiet />
                </Show>
              </div>
            </section>
          )}
        </For>
      </div>
    </Show>
  );
}

/** One lecture's row of pages under a thin heading; rows after the first get a hairline. */
function Row(props: { title: string; line?: string; items: CardItem[]; quiet?: boolean }) {
  return (
    <div class="pb-7 [&+div]:border-t [&+div]:border-line [&+div]:pt-6 sm:pb-8">
      <div class="mb-4 flex min-w-0 flex-wrap items-baseline gap-x-2.5 gap-y-0.5 sm:mb-5">
        <h3 class={`min-w-0 text-[17px] font-medium tracking-[-0.01em] ${props.quiet ? 'text-muted' : ''}`}>{props.title}</h3>
        <Show when={props.line}>
          <span class="text-[13px] text-faint">{props.line}</span>
        </Show>
      </div>
      <div class="grid grid-cols-2 gap-4 sm:gap-5 lg:grid-cols-3 lg:gap-[30px]">
        <For each={props.items}>{(item) => <ItemCard item={item} />}</For>
      </div>
    </div>
  );
}
