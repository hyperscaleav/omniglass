// Where a docs page's screenshot recipes live: its sidecar,
// docs/src/content/shots/<page path under content/docs>.yaml, a top-level
// `screenshots:` list (and `walkthroughs:`, which the capture ignores). The docs
// build reads the same files by the same rule (docs/src/plugins/shot-recipes.mjs)
// and docslint fails a page that still carries the keys in its frontmatter.
import { load } from 'js-yaml';
import { readFile, readdir } from 'node:fs/promises';
import { join, relative } from 'node:path';

export const DOCS_CONTENT = 'docs/src/content/docs';
export const SHOTS_CONTENT = 'docs/src/content/shots';

/** Every .md/.mdx page under dir. */
export async function walkPages(dir = DOCS_CONTENT) {
  const files = [];
  for (const entry of await readdir(dir, { withFileTypes: true })) {
    const p = join(dir, entry.name);
    if (entry.isDirectory()) files.push(...(await walkPages(p)));
    else if (entry.name.endsWith('.md') || entry.name.endsWith('.mdx')) files.push(p);
  }
  return files;
}

/** The sidecar path of a page file under DOCS_CONTENT. */
export function sidecarOf(page, docs = DOCS_CONTENT, shots = SHOTS_CONTENT) {
  return join(shots, relative(docs, page).replace(/\.(md|mdx)$/, '.yaml'));
}

/**
 * The recipes a page declares, { screenshots: [], walkthroughs: [] }; empty
 * when it has no sidecar.
 */
export async function readRecipes(page, docs = DOCS_CONTENT, shots = SHOTS_CONTENT) {
  let text;
  try {
    text = await readFile(sidecarOf(page, docs, shots), 'utf8');
  } catch (e) {
    if (e.code === 'ENOENT') return { screenshots: [], walkthroughs: [] };
    throw e;
  }
  const data = load(text) ?? {};
  return { screenshots: data.screenshots ?? [], walkthroughs: data.walkthroughs ?? [] };
}

/** Every declared screenshot, each with the page file it was declared for. */
export async function collectScreenshots(docs = DOCS_CONTENT, shots = SHOTS_CONTENT) {
  const specs = [];
  for (const file of await walkPages(docs)) {
    for (const s of (await readRecipes(file, docs, shots)).screenshots) specs.push({ ...s, file });
  }
  return specs;
}
