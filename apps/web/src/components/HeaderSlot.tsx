import { createContext, createSignal, onCleanup, Show, useContext, type ParentProps } from 'solid-js';
import { Portal } from 'solid-js/web';

/**
 * Page controls outside the page, in the bar at the top of the page's pane:
 * its title at the start, controls after it, actions at the end. The layout
 * renders the slots; a page fills them with <HeaderTitle>, <HeaderActions>
 * and <HeaderEndActions>, which disappear with the page. <Focus> hides the
 * sidebar.
 */
type Slot = {
  el: () => HTMLElement | undefined;
  set: (el: HTMLElement | undefined) => void;
  /** Whether a page fills the slot. */
  used: () => boolean;
  use: (delta: number) => void;
};
type Slots = { title: Slot; header: Slot; end: Slot; focus: Slot };
const SlotContext = createContext<Slots>();

function createSlot(): Slot {
  const [el, set] = createSignal<HTMLElement>();
  const [count, setCount] = createSignal(0);
  return { el, set, used: () => count() > 0, use: (delta) => setCount((n) => n + delta) };
}

export function HeaderSlotProvider(props: ParentProps) {
  return (
    <SlotContext.Provider value={{ title: createSlot(), header: createSlot(), end: createSlot(), focus: createSlot() }}>
      {props.children}
    </SlotContext.Provider>
  );
}

/** Whether the current page shows its own title at the start of the bar. */
export function useHeaderTitleUsed() {
  const slots = useContext(SlotContext);
  return () => slots?.title.used() ?? false;
}

/** Whether the current page takes the whole window, without the sidebar. */
export function useFocused() {
  const slots = useContext(SlotContext);
  return () => slots?.focus.used() ?? false;
}

/** Hides the sidebar while the page shows: its own title and way back stand in the bar. */
export function Focus() {
  const slot = useContext(SlotContext)?.focus;
  slot?.use(1);
  onCleanup(() => slot?.use(-1));
  return null;
}

function Outlet(props: { slot?: Slot; class?: string }) {
  onCleanup(() => props.slot?.set(undefined));
  return <div ref={(el) => props.slot?.set(el)} class={props.class} />;
}

function Fill(props: ParentProps<{ slot?: Slot }>) {
  const slot = props.slot;
  slot?.use(1);
  onCleanup(() => slot?.use(-1));
  return (
    <Show when={props.slot?.el()}>
      {(mount) => (
        // The portal's wrapper must not break the slot's flex row.
        <Portal mount={mount()} ref={(el) => (el.style.display = 'contents')}>
          {props.children}
        </Portal>
      )}
    </Show>
  );
}

export function HeaderSlot(props: { class?: string }) {
  return <Outlet slot={useContext(SlotContext)?.header} class={props.class} />;
}

export function HeaderActions(props: ParentProps) {
  return <Fill slot={useContext(SlotContext)?.header}>{props.children}</Fill>;
}

/** The start of the bar: a page's own title, or Oyl's name. */
export function HeaderTitleSlot(props: { class?: string }) {
  return <Outlet slot={useContext(SlotContext)?.title} class={props.class} />;
}

export function HeaderTitle(props: ParentProps) {
  return <Fill slot={useContext(SlotContext)?.title}>{props.children}</Fill>;
}

/** The end of the bar. */
export function HeaderEndSlot(props: { class?: string }) {
  return <Outlet slot={useContext(SlotContext)?.end} class={props.class} />;
}

export function HeaderEndActions(props: ParentProps) {
  return <Fill slot={useContext(SlotContext)?.end}>{props.children}</Fill>;
}
