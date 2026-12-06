import { A } from '@solidjs/router';
import { Show } from 'solid-js';
import { Menu, PanelLeftClose, PanelLeftOpen, X } from 'lucide-solid';
import { HeaderEndSlot, HeaderSlot, HeaderTitleSlot, useFocused, useHeaderTitleUsed } from './HeaderSlot';

/** Oyl's mark: the glass tile with its drop (assets/logo.png). */
export function Logo(props: { class?: string }) {
  return <img src="/oyl-logo.png" alt="" width="256" height="252" draggable={false} class={`shrink-0 select-none ${props.class ?? 'h-8 w-8'}`} aria-hidden="true" />;
}

/** ChatGPT's mark, in the current color. */
export function ChatGPTMark(props: { size: number; class?: string }) {
  return (
    <svg viewBox="0 0 24 24" width={props.size} height={props.size} fill="currentColor" class={`shrink-0 ${props.class ?? ''}`} aria-hidden="true">
      <path d="M22.282 9.821a5.985 5.985 0 0 0-.516-4.911 6.046 6.046 0 0 0-6.51-2.9A6.065 6.065 0 0 0 4.981 4.182a5.985 5.985 0 0 0-3.998 2.9 6.046 6.046 0 0 0 .743 7.097 5.98 5.98 0 0 0 .51 4.911 6.051 6.051 0 0 0 6.515 2.9A5.985 5.985 0 0 0 13.26 24a6.056 6.056 0 0 0 5.772-4.206 5.99 5.99 0 0 0 3.997-2.9 6.056 6.056 0 0 0-.747-7.073zM13.26 22.43a4.476 4.476 0 0 1-2.876-1.04l.141-.081 4.779-2.758a.795.795 0 0 0 .392-.681v-6.737l2.02 1.168a.071.071 0 0 1 .038.052v5.583a4.504 4.504 0 0 1-4.494 4.494zM3.6 18.304a4.47 4.47 0 0 1-.535-3.014l.142.085 4.783 2.759a.771.771 0 0 0 .78 0l5.843-3.369v2.332a.08.08 0 0 1-.033.062L9.74 19.95a4.5 4.5 0 0 1-6.14-1.646zM2.34 7.896a4.485 4.485 0 0 1 2.366-1.973V11.6a.766.766 0 0 0 .388.676l5.815 3.355-2.02 1.168a.076.076 0 0 1-.071 0l-4.83-2.786A4.504 4.504 0 0 1 2.34 7.872zm16.597 3.855-5.833-3.387L15.119 7.2a.076.076 0 0 1 .071 0l4.83 2.791a4.494 4.494 0 0 1-.676 8.105v-5.678a.79.79 0 0 0-.407-.667zm2.01-3.023-.141-.085-4.774-2.782a.776.776 0 0 0-.785 0L9.409 9.23V6.897a.066.066 0 0 1 .028-.061l4.83-2.787a4.5 4.5 0 0 1 6.68 4.66zm-12.64 4.135-2.02-1.164a.08.08 0 0 1-.038-.057V6.075a4.5 4.5 0 0 1 7.375-3.453l-.142.08L8.704 5.46a.795.795 0 0 0-.393.681zm1.097-2.365 2.602-1.5 2.607 1.5v2.999l-2.597 1.5-2.607-1.5z" />
    </svg>
  );
}

/**
 * The bar at the top of the page's pane: the page's title (or Oyl's name),
 * its controls, and its actions at the end. On phones it opens the sidebar.
 */
export function TopBar(props: { onMenu: () => void; menuOpen: boolean; sideOpen: boolean; onSide: () => void }) {
  const titled = useHeaderTitleUsed();
  const focused = useFocused();

  return (
    <header class="relative flex h-[60px] shrink-0 items-center gap-2 border-b border-line px-3 sm:px-5">
      {/* A page in focus has no sidebar to open: its own way back stands here. */}
      <Show when={!focused()}>
        <button
          type="button"
          class="-ml-1 inline-flex h-11 w-11 shrink-0 items-center justify-center rounded-lg text-muted hover:bg-soft hover:text-fg md:hidden"
          aria-label={props.menuOpen ? 'Close navigation' : 'Open navigation'}
          aria-expanded={props.menuOpen}
          aria-controls="app-navigation"
          onClick={props.onMenu}
        >
          {props.menuOpen ? <X size={20} stroke-width={1.75} /> : <Menu size={20} stroke-width={1.75} />}
        </button>
        <button
          type="button"
          class="-ml-1.5 hidden h-9 w-9 shrink-0 items-center justify-center rounded-lg text-muted hover:bg-soft hover:text-fg md:inline-flex"
          aria-label={props.sideOpen ? 'Hide sidebar' : 'Show sidebar'}
          title={`${props.sideOpen ? 'Hide' : 'Show'} sidebar (⌘\\)`}
          aria-expanded={props.sideOpen}
          aria-controls="app-navigation"
          onClick={props.onSide}
        >
          {props.sideOpen ? <PanelLeftClose size={18} stroke-width={1.75} /> : <PanelLeftOpen size={18} stroke-width={1.75} />}
        </button>
      </Show>
      <Show when={!titled()}>
        <A href="/" class="inline-flex min-w-0 shrink-0 items-center gap-2.5 text-[16px] font-medium tracking-tight" aria-label="Oyl home">
          <Logo class="h-5 w-5 rounded-[5px]" /> Oyl
        </A>
      </Show>
      <HeaderTitleSlot class="flex min-w-0 shrink items-center empty:hidden" />
      <HeaderSlot class="flex min-w-0 flex-1 items-center gap-2" />
      <HeaderEndSlot class="flex shrink-0 items-center gap-1.5 empty:hidden sm:gap-2" />
    </header>
  );
}
