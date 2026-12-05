/**
 * The first lines of a text as a card shows them (components/page.tsx,
 * DocCard): headings, paragraphs and list items, stripped of their markup and
 * cut once the card is full. Markdown or LaTeX; both are read loosely, a card
 * only previews.
 */
export type Block = { kind: 'h' | 'h2' | 'p' | 'ul'; text: string; items?: string[] };

/** Roughly what a card shows before its text has faded out. */
const BUDGET = 640;

export function excerpt(source: string | null | undefined, format: 'markdown' | 'tex' = 'markdown'): Block[] {
  if (!source) return [];
  return format === 'tex' ? texBlocks(source) : markdownBlocks(source);
}

/** Inline Markdown as plain text: links keep their text, marks and math delimiters go. */
const inlineMarkdown = (s: string) =>
  s
    .replace(/!\[[^\]]*\]\([^)]*\)/g, '')
    .replace(/\[([^\]]*)\]\([^)]*\)/g, '$1')
    .replace(/<[^>]+>/g, '')
    .replace(/(\*\*|__|\*|_|`|~~)/g, '')
    .replace(/\$+/g, '')
    .replace(/\\([a-zA-Z]+)/g, '$1')
    .replace(/\s+/g, ' ')
    .trim();

function markdownBlocks(source: string): Block[] {
  const blocks: Block[] = [];
  let used = 0;
  let para: string[] = [];
  let list: string[] | null = null;
  let fence = false;
  let headings = 0;

  const push = (b: Block) => {
    if (used >= BUDGET) return;
    blocks.push(b);
    used += b.text.length + (b.items?.join(' ').length ?? 0);
  };
  const flush = () => {
    if (para.length) push({ kind: 'p', text: para.join(' ') });
    if (list?.length) push({ kind: 'ul', text: '', items: list });
    para = [];
    list = null;
  };

  const lines = source.replace(/^---\n[\s\S]*?\n---\n/, '').split('\n');
  for (const raw of lines) {
    if (used >= BUDGET) break;
    const line = raw.trim();
    if (/^(```|~~~)/.test(line)) {
      flush();
      fence = !fence;
      continue;
    }
    if (fence || line.startsWith('|') || line.startsWith('$$') || /^(-{3,}|\*{3,}|_{3,})$/.test(line)) continue;
    if (!line) {
      flush();
      continue;
    }
    const heading = line.match(/^#{1,6}\s+(.*)$/);
    if (heading) {
      flush();
      const text = inlineMarkdown(heading[1]);
      if (text) push({ kind: headings++ === 0 ? 'h' : 'h2', text });
      continue;
    }
    const item = line.match(/^([-*+]|\d+[.)])\s+(.*)$/);
    if (item) {
      if (para.length) flush();
      const text = inlineMarkdown(item[2]);
      if (text) (list ??= []).push(text);
      continue;
    }
    if (list) flush();
    const text = inlineMarkdown(line.replace(/^>\s?/, ''));
    if (text) para.push(text);
  }
  flush();
  return blocks;
}

/** LaTeX as plain text: sections and items kept, commands unwrapped, the rest dropped. */
function texBlocks(source: string): Block[] {
  const start = source.indexOf('\\begin{document}');
  const body = (start >= 0 ? source.slice(start + 16) : source).replace(/(^|[^\\])%.*$/gm, '$1');
  const md = body
    .split('\n')
    .map((raw) => {
      const line = raw.trim();
      const section = line.match(/^\\(sub)*section\*?\{(.*)\}/);
      if (section) return `${section[1] ? '##' : '#'} ${section[2]}`;
      if (line.startsWith('\\item')) return `- ${line.slice(5)}`;
      if (/^\\(begin|end|label|maketitle|title|author|date|usepackage|documentclass|bibliography|includegraphics|centering|caption|newpage|clearpage|tableofcontents)\b/.test(line)) return '';
      return line;
    })
    .join('\n')
    .replace(/\\[a-zA-Z]+\*?(\[[^\]]*\])?\{([^{}]*)\}/g, '$2')
    .replace(/\\[a-zA-Z]+\*?/g, '')
    .replace(/[{}]/g, '')
    .replace(/~/g, ' ');
  return markdownBlocks(md);
}
