// Structural gate for the docs screenshots. Deterministic (no browser, no build):
// asserts the `screenshots` sidecar recipes and the committed PNGs are in sync, so a
// declared shot without an image, an orphan image with no declaration, or a
// duplicate id fails fast. It does NOT check the pixels are current (that is the
// job of `make docs-shots-check`, which re-captures and diffs).
//
// Run via `make docs-shots-verify`.
import { readdir } from 'node:fs/promises';
import { join } from 'node:path';
import { collectScreenshots } from './shotrecipes.mjs';
import { normalizeMask } from './shotmasklib.mjs';
import { normalizeStep } from './shotsteps.mjs';

const SHOTS = 'docs/public/screenshots';
const BASELINE = 'docs/screenshots/baseline';

const declared = new Map(); // id -> page
const errors = [];

for (const s of await collectScreenshots()) {
  const file = s.file;
  if (declared.has(s.id)) {
    errors.push(`duplicate screenshot id "${s.id}" (in ${file} and ${declared.get(s.id)})`);
  }
  declared.set(s.id, file);
  // A malformed step or mask entry would only surface mid-capture; name it here.
  for (const st of s.steps ?? []) {
    try {
      normalizeStep(st);
    } catch (e) {
      errors.push(`screenshot "${s.id}" (${file}): ${e.message}`);
    }
  }
  for (const m of s.mask ?? []) {
    try {
      normalizeMask(m);
    } catch (e) {
      errors.push(`screenshot "${s.id}" (${file}): ${e.message}`);
    }
  }
}

const onDisk = new Set(
  (await readdir(SHOTS).catch(() => []))
    .filter((f) => f.endsWith('.png'))
    .map((f) => f.replace(/\.png$/, '')),
);

for (const [id, page] of declared) {
  if (!onDisk.has(id)) {
    errors.push(`declared screenshot "${id}" (${page}) has no image at ${SHOTS}/${id}.png; run 'make docs-shots'`);
  }
}
for (const id of onDisk) {
  if (!declared.has(id)) {
    errors.push(`orphan image ${SHOTS}/${id}.png has no screenshots sidecar entry; remove it or declare it`);
  }
}

// Every clean shot has its masked baseline twin, and no baseline outlives its
// shot: the pair is captured by one run, so a missing half means a partial
// capture or a hand-deleted file, and the gate would silently diff nothing.
const baselines = new Set(
  (await readdir(BASELINE).catch(() => []))
    .filter((f) => f.endsWith('.png'))
    .map((f) => f.replace(/\.png$/, '')),
);
for (const id of onDisk) {
  if (!baselines.has(id)) {
    errors.push(`shot "${id}" has no masked baseline at ${BASELINE}/${id}.png; run 'make docs-shots'`);
  }
}
for (const id of baselines) {
  if (!onDisk.has(id)) {
    errors.push(`orphan baseline ${BASELINE}/${id}.png has no clean shot; run 'make docs-shots'`);
  }
}

if (errors.length > 0) {
  console.error('docs-shots-verify: FAIL');
  for (const e of errors) console.error('  - ' + e);
  process.exit(1);
}
console.log(`docs-shots-verify: OK (${declared.size} screenshots, all present, no orphans)`);
