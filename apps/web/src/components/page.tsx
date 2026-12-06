import { A } from '@solidjs/router';
import { createSignal, For, type JSX, Match, Show, Switch } from 'solid-js';
import { File } from 'lucide-solid';
import type { Block } from '../lib/excerpt';
import { formatDate } from './ui';

/*
 * The parts a page is made of in Oyl's window look: tabs as pills under the
 * page's bar, a hero (icon tile and title), a band of document cards whose
 * text fades out, and folding sections of rows in two columns.
 */

/** The small triangle of something that folds: pointing right when closed, down when open. */
export function Caret(props: { open?: boolean; class?: string }) {
  return (
    <svg viewBox="0 0 8 8" aria-hidden="true" class={`h-2 w-2 shrink-0 fill-current transition-transform duration-150 ${props.open ? 'rotate-90' : ''} ${props.class ?? ''}`}>
      <path d="M2 .8 6.6 4 2 7.2z" />
    </svg>
  );
}

/** A round button in a page's bar ("+ Add"). Quiet ones have no edge until hovered. */
export const pillClass = (quiet = false) =>
  `inline-flex h-11 shrink-0 items-center justify-center gap-1.5 whitespace-nowrap rounded-full px-3.5 text-[15px] transition-colors disabled:pointer-events-none disabled:opacity-40 md:h-[38px] ${
    quiet ? 'text-muted hover:bg-soft hover:text-fg' : 'border border-line bg-surface text-fg shadow-card hover:bg-soft'
  }`;

/** A page's tabs: pills in a row under the bar, the selected one filled. */
export function PillTabs<T extends string>(props: {
  tabs: readonly { value: T; label: string }[];
  value: T;
  onChange: (value: T) => void;
  label: string;
  /** Tab ids are `${id}-${value}`; the panel's id is `${id}-panel`. */
  id: string;
}) {
  return (
    <div role="tablist" aria-label={props.label} class="flex gap-2 overflow-x-auto px-4 pt-3 [scrollbar-width:none] sm:px-5">
      <For each={props.tabs}>
        {(t) => (
          <button
            type="button"
            role="tab"
            id={`${props.id}-${t.value}`}
            aria-selected={props.value === t.value}
            aria-controls={`${props.id}-panel`}
            class={`h-11 shrink-0 rounded-full border px-4 text-[15px] transition-colors md:h-9 ${
              props.value === t.value ? 'border-transparent bg-hover text-fg' : 'border-line bg-surface text-fg hover:bg-soft'
            }`}
            onClick={() => props.onChange(t.value)}
          >
            {t.label}
          </button>
        )}
      </For>
    </div>
  );
}

/** The square a page's icon sits in, above its title. */
export function IconTile(props: { children: JSX.Element; class?: string }) {
  return <div class={`grid h-10 w-10 shrink-0 place-items-center rounded-[9px] bg-hover ${props.class ?? ''}`}>{props.children}</div>;
}

/** A page's head: its icon, its title, and a line under it. */
export function PageHero(props: { icon: JSX.Element; title: JSX.Element; children?: JSX.Element }) {
  return (
    <header class="min-w-0">
      {props.icon}
      <h1 class="mt-7 break-words text-[28px] font-medium leading-[1.12] tracking-[-0.022em] sm:mt-8 sm:text-[32px]">{props.title}</h1>
      <Show when={props.children}>
        <div class="mt-2.5 max-w-2xl break-words text-[15px] leading-snug text-muted sm:text-[16px]">{props.children}</div>
      </Show>
    </header>
  );
}

/** A row of document cards on a band that fades out at its foot. */
export function DocBand(props: { label: string; children: JSX.Element }) {
  return (
    <section class="doc-band" aria-label={props.label}>
      <div class="doc-band-row">{props.children}</div>
    </section>
  );
}

export type DocCardProps = {
  href: string;
  /** In the accent: what kind of thing the card opens. */
  icon: JSX.Element;
  title: string;
  meta: string;
  blocks: Block[];
  /** More than one: sheets stack behind the card, the count in a badge. */
  count?: number | null;
  countLabel?: string;
  /** The big page of the course overview (CourseTimeline.tsx): larger type on wide screens. */
  large?: boolean;
  /** A color the page's edge takes on, to mark the lecture a row is about. */
  frame?: string;
};

/** A document as a card: its icon, title and when, then its first lines fading out. */
export function DocCard(props: DocCardProps) {
  const stacked = () => (props.count ?? 0) > 1;
  return (
    <div class="relative min-w-0">
      <Show when={stacked()}>
        <div class="doc-sheet one" aria-hidden="true" />
        <div class="doc-sheet two" aria-hidden="true" />
      </Show>
      <A
        href={props.href}
        class={`doc-page z-[1] block px-5 pt-5 ${props.large ? 'doc-page-lg' : ''}`}
        style={props.frame ? { 'outline-color': `color-mix(in srgb, ${props.frame} 40%, var(--sheet-edge))` } : undefined}
      >
        <span class="doc-icon flex text-accent">{props.icon}</span>
        <h3 class="doc-title mt-3.5 line-clamp-2 break-words pr-3 text-[16px] font-medium leading-tight tracking-[-0.015em]">{props.title}</h3>
        <p class="doc-meta mt-2 truncate text-[11px] text-sheet-muted">{props.meta}</p>
        <div class="doc-rule mt-3.5 h-px bg-sheet-line" aria-hidden="true" />
        <div class="doc-fade mt-3.5 break-words text-[10.5px] leading-normal text-sheet-muted">
          <For each={props.blocks}>
            {(b) => (
              <Switch>
                <Match when={b.kind === 'h'}>
                  <h4>{b.text}</h4>
                </Match>
                <Match when={b.kind === 'h2'}>
                  <h5>{b.text}</h5>
                </Match>
                <Match when={b.kind === 'ul'}>
                  <ul>
                    <For each={b.items}>{(item) => <li>{item}</li>}</For>
                  </ul>
                </Match>
                <Match when={b.kind === 'p'}>
                  <p>{b.text}</p>
                </Match>
              </Switch>
            )}
          </For>
        </div>
      </A>
      <Show when={stacked()}>
        <span
          class="pointer-events-none absolute bottom-[18%] right-4 z-[2] inline-flex h-[30px] items-center gap-1.5 rounded-full bg-sheet pl-2.5 pr-3 text-[14px] text-sheet-ink tabular-nums shadow-sheet"
          title={props.countLabel}
        >
          <File size={15} stroke-width={1.6} aria-hidden="true" />
          {props.count}
          <Show when={props.countLabel}>
            <span class="sr-only">{props.countLabel}</span>
          </Show>
        </span>
      </Show>
    </div>
  );
}

/** Whether a folding section is open, as the student last left it on this device. */
export function createFold(id: string, initial = true) {
  const key = `oyl:fold:${id}`;
  let start = initial;
  try {
    const saved = localStorage.getItem(key);
    if (saved === '1' || saved === '0') start = saved === '1';
  } catch {
    // Storage off: every section starts as it is drawn.
  }
  const [open, setOpen] = createSignal(start);
  const toggle = () => {
    setOpen(!open());
    try {
      localStorage.setItem(key, open() ? '1' : '0');
    } catch {
      // Remembered for this page only.
    }
  };
  return [open, toggle] as const;
}

/** A folding section of a page: its title with a caret, then rows in two columns. */
export function ListSection(props: { id: string; title: string; children: JSX.Element; end?: JSX.Element }) {
  const [open, toggle] = createFold(props.id);
  return (
    <section class="mt-12 sm:mt-14" aria-label={props.title}>
      <div class="flex items-center gap-3">
        <button type="button" class="inline-flex h-11 items-center gap-2.5 text-[19px] font-medium tracking-[-0.015em] md:h-9" aria-expanded={open()} onClick={toggle}>
          {props.title}
          <Caret open={open()} class="h-[9px] w-[9px] text-muted" />
        </button>
        <Show when={open() && props.end}>{props.end}</Show>
      </div>
      <Show when={open()}>
        <ul class="mt-2.5 grid gap-x-8 gap-y-0.5 sm:grid-cols-[repeat(2,minmax(0,22.5rem))]">{props.children}</ul>
      </Show>
    </section>
  );
}

const rowClass = '-ml-2.5 flex h-11 w-full min-w-0 items-center gap-2.5 rounded-[9px] px-2.5 text-left text-[16px] transition-colors hover:bg-soft';

/** A row in a ListSection: an icon in its color, a name, and a quiet note at the end. */
export function ListRow(props: { href?: string; onClick?: () => void; icon: JSX.Element; label: JSX.Element; meta?: JSX.Element; title?: string; muted?: boolean }) {
  const inner = () => (
    <>
      <span class="flex shrink-0">{props.icon}</span>
      <span class={`min-w-0 truncate ${props.muted ? 'text-muted' : ''}`}>{props.label}</span>
      <Show when={props.meta}>
        <span class="ml-auto shrink-0 pl-3 text-[13px] text-faint">{props.meta}</span>
      </Show>
    </>
  );
  return (
    <li class="min-w-0">
      <Show
        when={props.href}
        fallback={
          <button type="button" class={rowClass} title={props.title} onClick={() => props.onClick?.()}>
            {inner()}
          </button>
        }
      >
        {(href) => (
          <A href={href()} class={rowClass} title={props.title}>
            {inner()}
          </A>
        )}
      </Show>
    </li>
  );
}

/** How long ago, as the cards and rows say it: "2h ago", "yesterday", then the date. */
export function ago(v: unknown, now = Date.now()): string {
  const t = (v instanceof Date ? v : new Date(String(v ?? ''))).getTime();
  if (!t) return '';
  const minutes = Math.round((now - t) / 60000);
  if (minutes < 1) return 'just now';
  if (minutes < 60) return `${minutes}m ago`;
  const hours = Math.round(minutes / 60);
  if (hours < 24) return `${hours}h ago`;
  const days = Math.round(hours / 24);
  if (days === 1) return 'yesterday';
  if (days < 7) return `${days}d ago`;
  return formatDate(v);
}
