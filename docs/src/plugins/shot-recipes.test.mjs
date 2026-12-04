import assert from 'node:assert/strict';
import { join } from 'node:path';
import { describe, it } from 'node:test';
import { declaredRecipeIds, docsRoot, readRecipes, shotsRoot, sidecarPath } from './shot-recipes.mjs';

describe('shot recipes', () => {
  it('puts a page sidecar at the same relative path with a .yaml extension', () => {
    assert.equal(sidecarPath(join(docsRoot, 'operator/alarms.md')), join(shotsRoot, 'operator/alarms.yaml'));
    assert.equal(sidecarPath(join(docsRoot, 'admin/access.mdx')), join(shotsRoot, 'admin/access.yaml'));
  });

  it('reads both lists from a sidecar', () => {
    const r = readRecipes(join(docsRoot, 'operator/alarms.md'));
    assert.deepEqual(declaredRecipeIds(join(docsRoot, 'operator/alarms.md'), 'walkthroughs'), new Set(['find-a-cleared-alarm']));
    assert.ok(r.screenshots.some((s) => s.id === 'alarm-queue' && s.path.startsWith('/web/alarms')));
  });

  it('reads nothing for a page with no sidecar', () => {
    assert.deepEqual(readRecipes(join(docsRoot, 'start/index.md')), { screenshots: [], walkthroughs: [] });
  });
});
