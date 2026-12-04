import assert from 'node:assert/strict';
import { join } from 'node:path';
import { describe, it } from 'node:test';
import { declaredRecipeIds, docsRoot, readRecipes, shotsRoot, sidecarPath } from './shot-recipes.mjs';

describe('shot recipes', () => {
  it('puts a page sidecar at the same relative path with a .yaml extension', () => {
    assert.equal(sidecarPath(join(docsRoot, 'user-guide/daily-work/alarms.md')), join(shotsRoot, 'user-guide/daily-work/alarms.yaml'));
    assert.equal(sidecarPath(join(docsRoot, 'admin-guide/access/roles.mdx')), join(shotsRoot, 'admin-guide/access/roles.yaml'));
  });

  it('reads both lists from a sidecar', () => {
    const r = readRecipes(join(docsRoot, 'user-guide/daily-work/alarms.md'));
    assert.deepEqual(declaredRecipeIds(join(docsRoot, 'user-guide/daily-work/alarms.md'), 'walkthroughs'), new Set(['find-a-cleared-alarm']));
    assert.ok(r.screenshots.some((s) => s.id === 'alarm-queue' && s.path.startsWith('/web/alarms')));
  });

  it('reads nothing for a page with no sidecar', () => {
    assert.deepEqual(readRecipes(join(docsRoot, 'getting-started/index.md')), { screenshots: [], walkthroughs: [] });
  });
});
