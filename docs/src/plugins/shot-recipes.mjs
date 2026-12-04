// A page's screenshot and walkthrough recipes live in a sidecar, not its
// frontmatter: src/content/shots/<page path under content/docs>.yaml, holding
// top-level `screenshots:` and `walkthroughs:` lists (the same entries the
// frontmatter once held). The recipes are selectors and step lists that would
// otherwise bury the page's prose, so the page keeps only its `::screenshot{#id}`
// and `::walkthrough{#id}` directives. This is the one reader the docs build
// shares (the directive plugins, check-embeds, copy-walkthroughs); the capture
// (web/e2e/shotrecipes.mjs) and the Go lint (internal/docslint) read the same
// files by the same path rule.
import { existsSync, readFileSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { parse } from 'yaml';

export const docsRoot = fileURLToPath(new URL('../content/docs', import.meta.url));
export const shotsRoot = fileURLToPath(new URL('../content/shots', import.meta.url));

/**
 * The sidecar path for a page file (absolute or under docsRoot).
 * @param {string} pagePath
 */
export function sidecarPath(pagePath) {
  const rel = pagePath.startsWith(docsRoot) ? relative(docsRoot, pagePath) : pagePath;
  return join(shotsRoot, rel.replace(/\.(md|mdx)$/, '.yaml'));
}

/**
 * The recipes a page declares: { screenshots: [], walkthroughs: [] }, empty when
 * the page has no sidecar.
 * @param {string} pagePath
 * @returns {{ screenshots: any[], walkthroughs: any[] }}
 */
export function readRecipes(pagePath) {
  const path = sidecarPath(pagePath);
  if (!existsSync(path)) return { screenshots: [], walkthroughs: [] };
  const data = parse(readFileSync(path, 'utf8')) ?? {};
  return { screenshots: data.screenshots ?? [], walkthroughs: data.walkthroughs ?? [] };
}

/**
 * The ids a page declares under `key`.
 * @param {string} pagePath
 * @param {'screenshots' | 'walkthroughs'} key
 * @returns {Set<string>}
 */
export function declaredRecipeIds(pagePath, key) {
  return new Set(readRecipes(pagePath)[key].map((s) => s.id));
}
