// check-walkthrough-embeds runs after `astro build` (#926) and holds every
// built walkthrough embed to the files this build shipped:
//
//   - every walkthrough asset a built page references (a still, the animated
//     video and its link) exists in the build output;
//   - every embed ships its video (#939): the mp4 is a declared walkthrough's
//     asset, played with controls, never optional; and
//   - every embed is what the shipped manifest renders now (compared in
//     canonical form, since Astro's serializer rewrites the same markup:
//     canonicalEmbed); and
//   - every still embed (`::walkthrough-still{#id step=N}`, one step inline) is
//     what the shipped manifest renders for that step now, the same way. A
//     still needs no video: a page may show stills without the full embed.
//
// Astro caches each rendered page keyed on the page's own content; it does not
// know the embed depends on walkthrough.json. So a re-copied walkthrough (new
// captions, a new still count) leaves a cached render that says the old thing. `pnpm build` forces
// Astro whenever those inputs change (astro-build.mjs, #937), so through it this
// check should never fire for staleness; it is the backstop that turns a stale
// render from any other path (a bare `astro build`) into a failed build.
import { existsSync, readFileSync, readdirSync, statSync } from 'node:fs';
import { join, relative } from 'node:path';
import { fileURLToPath } from 'node:url';
import { BASE, canonicalEmbed, findEmbeds, renderWalkthrough, stillProblems, videoName } from '../src/plugins/walkthrough-embed.mjs';

const dist = fileURLToPath(new URL('../dist', import.meta.url));
const ref = /(?:src|srcset|href|poster)="(\/walkthroughs\/[^"]+)"/g;

function* html(dir) {
  for (const name of readdirSync(dir)) {
    const path = join(dir, name);
    if (statSync(path).isDirectory()) yield* html(path);
    else if (name.endsWith('.html')) yield path;
  }
}

const problems = [];
let refs = 0;
let embeds = 0;
let stills = 0;
for (const page of html(dist)) {
  const text = readFileSync(page, 'utf8');
  const where = relative(dist, page);
  for (const m of text.matchAll(ref)) {
    refs++;
    if (!existsSync(join(dist, decodeURIComponent(m[1])))) problems.push(`${where}: references ${m[1]}, which the build did not ship`);
  }
  for (const { id, html: built } of findEmbeds(text)) {
    embeds++;
    const dir = join(dist, BASE, id);
    let want;
    try {
      if (!existsSync(join(dir, videoName(id)))) {
        problems.push(`${where}: walkthrough "${id}" ships no ${BASE}/${id}/${videoName(id)}; re-run make docs-walkthroughs and commit the video`);
      }
      const manifest = JSON.parse(readFileSync(join(dir, 'walkthrough.json'), 'utf8'));
      want = renderWalkthrough(manifest);
    } catch (e) {
      problems.push(`${where}: walkthrough "${id}" cannot be re-rendered from the shipped manifest: ${e.message}`);
      continue;
    }
    if (canonicalEmbed(built) !== canonicalEmbed(want)) problems.push(`${where}: walkthrough "${id}" is not what its shipped manifest renders (a stale cached render)`);
  }
  const found = stillProblems(text, (id) => JSON.parse(readFileSync(join(dist, BASE, id, 'walkthrough.json'), 'utf8')));
  stills += found.count;
  for (const p of found.problems) problems.push(`${where}: ${p}`);
}

if (problems.length) {
  console.error(`${problems.length} walkthrough embed problem(s); build through \`pnpm build\` in docs/, which forces Astro when a walkthrough changes (or run \`pnpm astro build --force\`):`);
  for (const p of [...new Set(problems)]) console.error('  ' + p);
  process.exit(1);
}
console.log(`check-walkthrough-embeds: OK (${embeds} embeds and ${stills} stills match their manifests, ${refs} walkthrough references all shipped)`);
