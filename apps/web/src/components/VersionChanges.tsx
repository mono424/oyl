import { For, Show } from 'solid-js';
import type { Piece } from '../lib/text-diff';

/** What a revision changed: added and removed text, a few lines around each change. */
export function VersionChanges(props: { pieces: Piece[]; first: boolean }) {
  return (
    <Show
      when={props.pieces.some((p) => p.kind === 'added' || p.kind === 'removed')}
      fallback={<p class="text-[14px] text-muted">{props.first ? 'This revision has no text.' : 'The text did not change in this revision.'}</p>}
    >
      <Show when={props.first}>
        <p class="mb-3 text-[13px] text-muted">The first revision: all of its text is new.</p>
      </Show>
      <div class="whitespace-pre-wrap break-words font-mono text-[13px] leading-relaxed">
        <For each={props.pieces}>
          {(piece) =>
            piece.kind === 'skip' ? (
              <div class="my-3 select-none border-y border-line py-1 text-center font-sans text-[12px] text-faint">
                {piece.lines.toLocaleString()} unchanged {piece.lines === 1 ? 'line' : 'lines'}
              </div>
            ) : piece.kind === 'added' ? (
              <ins class="rounded-sm bg-success/15 text-fg no-underline">{piece.text}</ins>
            ) : piece.kind === 'removed' ? (
              <del class="rounded-sm bg-danger-soft text-danger">{piece.text}</del>
            ) : (
              <span class="text-muted">{piece.text}</span>
            )
          }
        </For>
      </div>
    </Show>
  );
}

