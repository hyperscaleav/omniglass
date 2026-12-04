import { adrPath, parseDecisions } from './decisions.mjs';

// Parsed docs content for the llms.txt / llms-full.txt artifacts.
// Reads the raw markdown at build time (no content-layer body dependency), so the
// generated files always match the docs. .mdx pages (live components) are excluded
// by the `*.md` glob.
const raw = import.meta.glob('/src/content/docs/**/*.md', {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>;

// The decision log keeps one file per ADR (#3118), each its own page; the
// full-text artifact carries every one after the docs pages.
const decisionFiles = import.meta.glob('/src/content/decisions/*.md', {
  query: '?raw',
  import: 'default',
  eager: true,
}) as Record<string, string>;

export interface DocPage {
  slug: string;
  url: string;
  section: 'Overview' | 'Architecture' | 'Contributing' | 'Decisions';
  title: string;
  description: string;
  body: string;
}

function field(frontmatter: string, key: string): string {
  const m = frontmatter.match(new RegExp(`^${key}:\\s*(.*)$`, 'm'));
  let v = m ? m[1].trim() : '';
  if (/^".*"$/.test(v) || /^'.*'$/.test(v)) v = v.slice(1, -1);
  return v;
}

function parse(path: string, src: string): DocPage {
  const fm = src.match(/^---\r?\n([\s\S]*?)\r?\n---\r?\n?/);
  const frontmatter = fm ? fm[1] : '';
  const body = (fm ? src.slice(fm[0].length) : src).trim();
  const rel = path.replace('/src/content/docs/', '').replace(/\.md$/, '');
  const slug = rel === 'index' ? '' : rel.replace(/\/index$/, '');
  const url = '/' + (slug ? slug + '/' : '');
  const section = slug.startsWith('architecture')
    ? 'Architecture'
    : slug.startsWith('contributing')
      ? 'Contributing'
      : 'Overview';
  return {
    slug,
    url,
    section,
    title: field(frontmatter, 'title') || slug || 'Omniglass',
    description: field(frontmatter, 'description'),
    body,
  };
}

// Journey order: site index, then Start here in reading order, then the rest alphabetically.
const PRIORITY = ['', 'start', 'start/what-omniglass-is', 'start/the-model', 'start/first-ten-minutes'];
const rank = (slug: string) => {
  const i = PRIORITY.indexOf(slug);
  return i === -1 ? PRIORITY.length : i;
};

export const pages: DocPage[] = Object.entries(raw)
  .map(([path, src]) => parse(path, src))
  .sort((a, b) => rank(a.slug) - rank(b.slug) || a.slug.localeCompare(b.slug));

// Every ADR as its own page, in number order. llms.txt lists the three doc
// sections only; llms-full.txt carries these too.
export const decisionPages: DocPage[] = parseDecisions(
  Object.entries(decisionFiles).map(([path, text]) => ({ name: path.slice(path.lastIndexOf('/') + 1), text })),
).map((d) => ({
  slug: `architecture/decisions/${d.slug}`,
  url: adrPath(d.number),
  section: 'Decisions',
  title: `ADR-${d.number}: ${d.data.title}`,
  description: String(d.data.summary),
  body: d.body,
}));
