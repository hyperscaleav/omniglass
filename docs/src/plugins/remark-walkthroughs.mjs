// remarkWalkthroughs renders a `::walkthrough{#id}` leaf directive from the
// page's `walkthroughs` sidecar recipe (#926), exactly as `::screenshot` resolves
// against `screenshots` (the shared frontmatterDirective). The content comes from
// the recorder's manifest, copied with the stills into public/walkthroughs/<id>/
// by `make docs-walkthroughs`: the page never restates a caption, so a
// re-recorded walkthrough reaches the docs by a copy, not an edit.
//
// The video is committed with the stills (#939), and the embed plays it with
// controls; a declared walkthrough whose copy has no mp4 fails the page, as one
// with no manifest does.
//
// What this plugin reads is invisible to Astro's content cache, which keys a
// rendered page on the page's own content alone: after a re-copy, an unforced
// build serves the old render. Astro offers a
// remark plugin no way to declare the dependency, so the docs build digests
// what this plugin reads (scripts/lib/render-stamp.mjs) and forces Astro when
// the digest changes (scripts/astro-build.mjs, #937);
// scripts/check-walkthrough-embeds.mjs then re-renders every built embed from
// the shipped manifest and fails the build on any difference.
import { existsSync, readFileSync } from 'node:fs';
import { join } from 'node:path';
import { frontmatterDirective } from './frontmatter-directive.mjs';
import { renderWalkthrough, renderWalkthroughStill, stillStep, videoName } from './walkthrough-embed.mjs';

// The copied manifest a directive renders from, or a fail naming the make
// target that writes it. `directive` is the source text the message quotes.
function readManifest(publicDir, spec, directive, file, node) {
  const dir = join(publicDir, 'walkthroughs', spec.id);
  const manifestPath = join(dir, 'walkthrough.json');
  if (!existsSync(manifestPath)) {
    file.fail(
      `${directive} has no ${manifestPath}; record it (make walkthroughs ID=${spec.id}) and copy it (make docs-walkthroughs)`,
      node,
    );
  }
  const manifest = JSON.parse(readFileSync(manifestPath, 'utf8'));
  if (manifest.id !== spec.id) {
    file.fail(`${manifestPath} is walkthrough "${manifest.id}", not "${spec.id}"; re-run make docs-walkthroughs`, node);
  }
  return { dir, manifest };
}

// Both walkthrough directives resolve against the page's `walkthroughs`
// sidecar: `::walkthrough{#id}` embeds the whole recording, and
// `::walkthrough-still{#id step=N}` one step's still inline (a guide's numbered
// step). A page may use either or both for a declared walkthrough.
/** @param {{ publicDir: string }} opts the docs site's public/ directory */
export function remarkWalkthroughs({ publicDir }) {
  const embed = frontmatterDirective('walkthrough', 'walkthroughs', (spec, file, node) => {
    const { dir, manifest } = readManifest(publicDir, spec, `::walkthrough{#${spec.id}}`, file, node);
    if (!existsSync(join(dir, videoName(spec.id)))) {
      file.fail(
        `::walkthrough{#${spec.id}} has no ${join(dir, videoName(spec.id))}; re-run make docs-walkthroughs (it copies the video with the stills)`,
        node,
      );
    }
    return renderWalkthrough(manifest);
  });
  const still = frontmatterDirective('walkthrough-still', 'walkthroughs', (spec, file, node) => {
    const raw = node.attributes?.step;
    const directive = `::walkthrough-still{#${spec.id} step=${raw ?? ''}}`;
    const n = stillStep(raw);
    if (n === null) {
      file.fail(`${directive} needs a step number, e.g. ::walkthrough-still{#${spec.id} step=1}`, node);
    }
    const { manifest } = readManifest(publicDir, spec, directive, file, node);
    try {
      return renderWalkthroughStill(manifest, n);
    } catch (e) {
      file.fail(`${directive}: ${e instanceof Error ? e.message : e}`, node);
    }
  });
  return (tree, file) => {
    embed(tree, file);
    still(tree, file);
  };
}
