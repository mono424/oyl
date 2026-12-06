import type { JSX } from 'solid-js';
import { CircleHelp, FileCode2, FileText, MessageCircle, Sparkles } from 'lucide-solid';
import { excerpt } from '../lib/excerpt';
import { idKey } from '../lib/ids';
import { modeLabel } from '../lib/modes';
import { documentLook, documentPath } from './DocumentList';
import type { DocCardProps } from './page';

/*
 * What the band of cards on the home page and a course's overview shows: a
 * lecture, a document or a study session, as a DocCard. Each knows when it
 * last changed, so the band shows the latest first.
 */

export type CardItem = DocCardProps & {
  key: string;
  at: number;
  /** A document's card reads its text from its live entry file (CardBand.tsx). */
  doc?: { id: string; main: string; engine: string };
};

const time = (v: unknown) => (v instanceof Date ? v : new Date(String(v ?? ''))).getTime() || 0;
const big = { size: 21, 'stroke-width': 1.6 } as const;

type MaterialLike = { id: string; course: string; title: string; kind: string; content?: string | null; page_count?: number | null; updated_at?: unknown; created_at?: unknown };
type DocumentLike = { id: string; name: string; engine: string; main: string; kind?: string | null; updated_at?: unknown };
type CallLike = { id: string; mode: string; recap?: string | null; started_at?: unknown; material?: { title: string } | null };

export function materialCard(m: MaterialLike, meta: string): CardItem {
  return {
    key: m.id,
    at: time(m.updated_at ?? m.created_at),
    href: `/courses/${idKey(m.course)}/materials/${idKey(m.id)}`,
    icon: m.kind === 'tex' ? <FileCode2 {...big} /> : <FileText {...big} />,
    title: m.title,
    meta,
    blocks: excerpt(m.content, m.kind === 'tex' ? 'tex' : 'markdown'),
    count: m.kind === 'pdf' ? m.page_count : null,
    countLabel: m.page_count ? `${m.page_count} pages` : undefined,
  };
}

export function documentCard(d: DocumentLike, meta: string): CardItem {
  const look = documentLook(d);
  return {
    key: d.id,
    at: time(d.updated_at),
    href: documentPath(d.id),
    icon: <look.icon {...big} />,
    title: d.name,
    meta,
    blocks: [],
    doc: { id: d.id, main: d.main, engine: d.engine },
  };
}

/** A study session's mark: a spark to explain, a question to quiz, a bubble when the student asks. */
export function modeIcon(mode: string, props: { size: number; 'stroke-width'?: number; class?: string } = big): JSX.Element {
  if (mode === 'explain') return <Sparkles {...props} fill="currentColor" stroke-width={1.2} />;
  if (mode === 'quiz') return <CircleHelp {...props} />;
  return <MessageCircle {...props} />;
}

export function callCard(c: CallLike, courseTitle: string | undefined, meta: string): CardItem {
  return {
    key: c.id,
    at: time(c.started_at),
    href: `/calls/${idKey(c.id)}`,
    icon: modeIcon(c.mode),
    title: `${modeLabel(c.mode)}: ${c.material?.title ?? courseTitle ?? 'Whole course'}`,
    meta,
    blocks: excerpt(c.recap),
  };
}

/** The latest of each kind first, then by time: a band that shows a bit of everything. */
export function pickCards(groups: CardItem[][], max = 4): CardItem[] {
  const firsts = groups.map((g) => g[0]).filter(Boolean);
  const rest = groups.flatMap((g) => g.slice(1));
  const byTime = (a: CardItem, b: CardItem) => b.at - a.at;
  return [...firsts.sort(byTime), ...rest.sort(byTime)].slice(0, max).sort(byTime);
}
