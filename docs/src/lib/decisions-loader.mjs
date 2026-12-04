// decisionsLoader feeds the decision log's files (src/content/decisions/, one
// per ADR) to the `decisions` content collection (#3118): the ADR pages
// (src/pages/developer/architecture/decisions/[adr].astro) and the log's generated index
// (DecisionIndex.astro) both read it. The files keep their small line-grammar
// frontmatter (decisions.mjs, mirrored by internal/docslint), so this loader
// parses them rather than Astro's YAML glob loader. A malformed file or two
// files on one number throws here and fails the build, naming the file.
//
// Markdown renders through the site's own pipeline (renderMarkdown), the body
// as the page and the title, status and summary as inline HTML for the index.
// A file whose text is unchanged keeps its cached render.
import { fileURLToPath } from 'node:url';
import { parseDecisions, plainInline, readDecisionDir } from './decisions.mjs';

/** The <p> a one-line render is wrapped in, dropped so it sits in a cell or a heading. */
const unwrap = (html) => html.trim().replace(/^<p>([\s\S]*)<\/p>$/, '$1');

/** @returns {import('astro/loaders').Loader} */
export function decisionsLoader() {
  return {
    name: 'omniglass-decisions',
    load: async (ctx) => {
      const dir = fileURLToPath(new URL('content/decisions/', ctx.config.srcDir));
      const inline = async (md) => unwrap((await ctx.renderMarkdown(md)).html);

      const sync = async () => {
        const decisions = parseDecisions(readDecisionDir(dir));
        const keep = new Set();
        for (const d of decisions) {
          keep.add(d.slug);
          const digest = ctx.generateDigest(`${d.name}\0${JSON.stringify(d.data)}\0${d.body}`);
          if (ctx.store.get(d.slug)?.digest === digest) continue;
          const { title, date, status, summary, refs = [] } = d.data;
          ctx.store.set({
            id: d.slug,
            digest,
            body: d.body,
            rendered: await ctx.renderMarkdown(d.body),
            data: {
              number: d.number,
              value: d.value,
              suffix: d.suffix,
              file: d.name,
              title,
              plainTitle: plainInline(title),
              titleHtml: await inline(title),
              date,
              status,
              statusHtml: await inline(status),
              summary,
              summaryHtml: await inline(summary),
              refs,
            },
          });
        }
        for (const id of ctx.store.keys()) if (!keep.has(id)) ctx.store.delete(id);
      };

      await sync();
      // In dev, a decision added or edited re-syncs the collection.
      const { watcher } = ctx;
      if (watcher) {
        watcher.add(dir);
        watcher.on('all', (_event, path) => {
          if (path.startsWith(dir)) sync().catch((err) => ctx.logger.error(err.message));
        });
      }
    },
  };
}
