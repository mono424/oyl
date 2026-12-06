import { createMemo, For, Show } from 'solid-js';
import { useDb, useQuery } from '@spooky-sync/client-solid';
import type { schema } from '../schema.gen';
import { excerpt } from '../lib/excerpt';
import { qPaperFiles } from '../lib/query';
import type { CardItem } from './cards';
import { DocBand, DocCard } from './page';

/** The band of cards; a document's card shows the first lines of its entry file. */
export function CardBand(props: { label: string; items: CardItem[] }) {
  return (
    <DocBand label={props.label}>
      <For each={props.items}>{(item) => <ItemCard item={item} />}</For>
    </DocBand>
  );
}

/** A card for any item; a document's reads its live entry file. */
export function ItemCard(props: { item: CardItem }) {
  return (
    <Show when={props.item.doc} fallback={<DocCard {...props.item} />}>
      {(doc) => <DocumentCard item={props.item} doc={doc()} />}
    </Show>
  );
}

/** A document's card: its entry file's text as the sync node last folded it. */
function DocumentCard(props: { item: CardItem; doc: NonNullable<CardItem['doc']> }) {
  const db = useDb<typeof schema>();
  const files = useQuery(() => qPaperFiles(db, props.doc.id));
  const blocks = createMemo(() =>
    excerpt(
      files.data()?.find((f) => f.path === props.doc.main)?.content,
      props.doc.engine === 'markdown' ? 'markdown' : 'tex',
    ),
  );
  return <DocCard {...props.item} blocks={blocks()} />;
}
