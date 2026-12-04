// The docs scripts' shared walk over the docs pages (check-embeds.mjs,
// check-fragments.mjs, copy-walkthroughs.mjs). A page's embed declarations are
// not in its frontmatter: they are its sidecar recipes, read through
// src/plugins/shot-recipes.mjs.
import { readdirSync, statSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';

export const contentRoot = fileURLToPath(new URL('../../src/content/docs', import.meta.url));

/** Every .md/.mdx page under dir. */
export function* walkPages(dir = contentRoot) {
  for (const name of readdirSync(dir)) {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) yield* walkPages(path);
    else if (/\.(md|mdx)$/.test(name)) yield path;
  }
}
