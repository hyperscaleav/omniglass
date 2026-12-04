// check-fragment-pages runs after `astro build` and fails it when the decision log
// did not publish what its fragment directory holds (#1095). A render error on
// a .md page is swallowed (logged, page rendered empty, exit zero), and the
// decision index's anchors are computed apart from the headings they link, so
// the built pages are the only proof: every decision's index anchor must name a
// heading on the decision log.
import { readFileSync } from 'node:fs';
import { join } from 'node:path';
import { fileURLToPath } from 'node:url';
import { missingLogIds, readFragmentDir } from '../src/plugins/fragments.mjs';

const docs = fileURLToPath(new URL('..', import.meta.url));
const page = (slug) => readFileSync(join(docs, 'dist', slug, 'index.html'), 'utf8');
const dir = (name) => readFragmentDir(join(docs, 'src', 'content', name));

const failures = missingLogIds(page('architecture/decisions'), dir('decisions'));

if (failures.length > 0) {
  console.error(`check-fragment-pages: ${failures.length} problem(s):\n  ${failures.join('\n  ')}`);
  process.exit(1);
}
console.log(`check-fragment-pages: OK (${dir('decisions').length} decisions linked)`);
