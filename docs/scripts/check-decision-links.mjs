// check-decision-links runs after `astro build` (#1096, #3118). The decision log
// is one page per ADR, so it holds two things to the build output:
//
//   - every decision file under src/content/decisions/ published its page, and
//     the log's index lists each one;
//   - every link into the log, from any built page, lands on a built page: an
//     ADR page (/developer/architecture/decisions/adr-NNNN/) or the index. An anchor of
//     the old one-page log (#adr-NNNN-<slug>) is refused: cite the ADR's page.
import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { LOG_PATH, parseDecisions, readDecisionDir } from '../src/lib/decisions.mjs';
import { brokenDecisionLinks } from './lib/decision-links.mjs';

const docs = fileURLToPath(new URL('..', import.meta.url));
const dist = join(docs, 'dist');
const logDir = join(dist, ...LOG_PATH.split('/').filter(Boolean));
const indexPage = join(logDir, 'index.html');

function* html(dir) {
  for (const name of readdirSync(dir)) {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) yield* html(path);
    else if (name.endsWith('.html')) yield path;
  }
}

if (!existsSync(indexPage)) {
  console.error(`check-decision-links: ${relative(dist, indexPage)} is not in the build output; run it after \`astro build\``);
  process.exit(1);
}

const built = new Set(readdirSync(logDir).filter((n) => existsSync(join(logDir, n, 'index.html'))));
const decisions = parseDecisions(readDecisionDir(join(docs, 'src', 'content', 'decisions')));
const problems = [];
for (const d of decisions) {
  if (!built.has(d.slug)) problems.push(`${d.name}: no page was built at ${LOG_PATH}${d.slug}/`);
}
const rows = (readFileSync(indexPage, 'utf8').match(/\sdata-adr="/g) ?? []).length;
if (rows !== decisions.length) problems.push(`the index lists ${rows} decision(s), but src/content/decisions/ holds ${decisions.length}`);

for (const page of html(dist)) {
  const where = '/' + relative(dist, page).replace(/index\.html$/, '');
  for (const bad of brokenDecisionLinks(readFileSync(page, 'utf8'), built)) problems.push(`${where} -> ${bad}`);
}

if (problems.length) {
  console.error(`check-decision-links: ${problems.length} problem(s):`);
  for (const p of [...new Set(problems)]) console.error('  ' + p);
  process.exit(1);
}
console.log(`check-decision-links: OK (${decisions.length} ADR pages built and indexed; every link into the log lands on one)`);
