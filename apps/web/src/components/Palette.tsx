import { useNavigate } from '@solidjs/router';
import { type Component, createMemo, createSignal, For, onCleanup, onMount, Show } from 'solid-js';
import { useDb, useQuery } from '@spooky-sync/client-solid';
import { Folder, House, LayoutGrid, type LucideProps, PenLine, Search, Settings2 } from 'lucide-solid';
import type { schema } from '../schema.gen';
import { useAuth } from '../lib/auth';
import { idKey } from '../lib/ids';
import { courseColor } from '../lib/palette';
import { qCourses } from '../lib/query';
import { COURSE_SECTIONS } from './Sidebar';

type Item = { id: string; label: string; detail?: string; href: string; icon: Component<LucideProps>; color?: string };

/**
 * Search, from the sidebar or ⌘K: go to any page by name. Home, Settings,
 * each course and what it holds (its material, homework, sessions, ...).
 */
export function Palette(props: { onClose: () => void }) {
  const db = useDb<typeof schema>();
  const auth = useAuth();
  const navigate = useNavigate();
  const courses = useQuery(() => (auth.userId() ? qCourses(db, auth.userId()!) : null));
  const [text, setText] = createSignal('');
  const [index, setIndex] = createSignal(0);
  let list!: HTMLUListElement;

  const items = createMemo<Item[]>(() => [
    { id: 'home', label: 'Home', href: '/', icon: House },
    { id: 'documents', label: 'Documents', href: '/documents', icon: PenLine },
    ...(courses.data() ?? []).flatMap((c): Item[] => {
      const key = idKey(c.id);
      return [
        { id: key, label: c.title, detail: 'Course', href: `/courses/${key}`, icon: Folder, color: courseColor(c.color) },
        { id: `${key}-overview`, label: 'Overview', detail: c.title, href: `/courses/${key}`, icon: LayoutGrid },
        ...COURSE_SECTIONS.map((s) => ({ id: `${key}-${s.value}`, label: s.label, detail: c.title, href: `/courses/${key}?tab=${s.value}`, icon: s.icon })),
      ];
    }),
    { id: 'settings', label: 'Settings', href: '/settings', icon: Settings2 },
  ]);

  // Every word must appear in the name or its course.
  const shown = createMemo(() => {
    const words = text().toLowerCase().split(/\s+/).filter(Boolean);
    const all = items();
    if (!words.length) return all.filter((i) => !i.id.includes('-'));
    return all.filter((i) => words.every((w) => `${i.label} ${i.detail ?? ''}`.toLowerCase().includes(w)));
  });

  const go = (item: Item | undefined) => {
    if (!item) return;
    props.onClose();
    navigate(item.href);
  };

  const onKey = (e: KeyboardEvent) => {
    if (e.key === 'Escape') {
      e.preventDefault();
      props.onClose();
    } else if (e.key === 'ArrowDown' || e.key === 'ArrowUp') {
      e.preventDefault();
      const n = shown().length;
      if (!n) return;
      setIndex((i) => (i + (e.key === 'ArrowDown' ? 1 : n - 1)) % n);
      list.children[index()]?.scrollIntoView({ block: 'nearest' });
    } else if (e.key === 'Enter') {
      e.preventDefault();
      go(shown()[index()]);
    }
  };

  onMount(() => {
    const before = document.activeElement as HTMLElement | null;
    onCleanup(() => before?.focus?.());
  });

  return (
    <div class="fixed inset-0 z-50 flex items-start justify-center bg-[var(--overlay)] px-4 pt-[12vh]" onClick={(e) => e.target === e.currentTarget && props.onClose()}>
      <div role="dialog" aria-modal="true" aria-label="Search" class="w-full max-w-xl overflow-hidden rounded-2xl border border-line bg-raised shadow-raised" onKeyDown={onKey}>
        <div class="flex h-14 items-center gap-3 border-b border-line px-4">
          <Search size={18} stroke-width={1.75} class="shrink-0 text-muted" />
          <input
            class="form-input min-w-0 flex-1 bg-transparent outline-none placeholder:text-faint focus-visible:outline-none"
            placeholder="Go to a course, its material, sessions, papers…"
            value={text()}
            onInput={(e) => {
              setText(e.currentTarget.value);
              setIndex(0);
            }}
            aria-label="Search"
            aria-controls="palette-results"
            aria-activedescendant={shown()[index()] ? `palette-${shown()[index()].id}` : undefined}
            ref={(el) => queueMicrotask(() => el.focus())}
          />
          <kbd class="hidden shrink-0 rounded-md border border-line px-1.5 text-[11px] text-faint sm:inline">esc</kbd>
        </div>
        <ul ref={list} id="palette-results" role="listbox" class="scroll-quiet max-h-[min(24rem,60vh)] overflow-y-auto p-1.5">
          <For each={shown()} fallback={<li class="px-3 py-6 text-center text-[14px] text-muted">Nothing called that</li>}>
            {(item, i) => (
              <li
                id={`palette-${item.id}`}
                role="option"
                aria-selected={i() === index()}
                class={`flex h-11 cursor-pointer items-center gap-3 rounded-lg px-3 text-[15px] ${i() === index() ? 'bg-hover' : ''}`}
                onMouseMove={() => setIndex(i())}
                onClick={() => go(item)}
              >
                <item.icon
                  size={18}
                  stroke-width={1.6}
                  class={`shrink-0 ${item.color ? '' : 'text-muted'}`}
                  style={item.color ? { color: item.color } : undefined}
                  fill={item.color ?? 'none'}
                  fill-opacity={item.color ? 0.16 : undefined}
                />
                <span class="min-w-0 truncate">{item.label}</span>
                <Show when={item.detail}>
                  <span class="ml-auto shrink-0 truncate pl-3 text-[13px] text-faint">{item.detail}</span>
                </Show>
              </li>
            )}
          </For>
        </ul>
      </div>
    </div>
  );
}
