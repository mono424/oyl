import { FileText } from 'lucide-solid';
import { DocumentList, NewDocumentButton } from '../components/DocumentList';
import { HeaderEndActions, HeaderTitle } from '../components/HeaderSlot';
import { IconTile, PageHero } from '../components/page';

/**
 * Every document of the account (docs/documents.md), by course: what the
 * student writes here, homework, and the papers Oyl on the Mac syncs. A paper
 * from the Mac starts in no course; its row moves it to one.
 */
export default function DocumentsPage() {
  return (
    <div>
      <HeaderTitle>
        <span class="inline-flex items-center gap-2.5 text-[16px] font-medium tracking-tight">
          <FileText size={18} stroke-width={1.6} /> Documents
        </span>
      </HeaderTitle>
      <HeaderEndActions>
        <NewDocumentButton />
      </HeaderEndActions>
      <div class="page-column">
        <PageHero
          icon={
            <IconTile>
              <FileText size={23} stroke-width={1.6} class="text-accent" />
            </IconTile>
          }
          title="Documents"
        >
          Notes, homework and papers. Papers you write in Oyl on your Mac show up here too, written live in both places.
        </PageHero>
        <div class="mt-10 max-w-3xl">
          <DocumentList
            empty={
              <p class="rounded-2xl border border-dashed border-line px-6 py-10 text-center text-[15px] text-muted">
                No documents yet. Start one with New, answer an exercise sheet from its page, or turn on sync for a paper in Oyl on your Mac.
              </p>
            }
          />
        </div>
      </div>
    </div>
  );
}
