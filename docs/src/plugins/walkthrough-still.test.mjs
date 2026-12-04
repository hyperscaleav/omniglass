// The inline still of one walkthrough step (`::walkthrough-still{#id step=N}`):
// its renderer, the remark plugin's refusals, the pre-build scanner and the
// post-build check, each against a manifest shaped as the recorder writes it.
import assert from 'node:assert/strict';
import { mkdirSync, mkdtempSync, writeFileSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { describe, it } from 'node:test';
import { scanDirectives, scanStills } from '../../scripts/lib/embed-scan.mjs';
import { remarkWalkthroughs } from './remark-walkthroughs.mjs';
import { docsRoot } from './shot-recipes.mjs';
import { canonicalEmbed, findEmbeds, findStills, renderWalkthroughStill, stillProblems, stillStep } from './walkthrough-embed.mjs';

const manifest = (over = {}) => ({
  id: 'quick-start',
  title: 'Quick start',
  steps: [
    { n: 1, kind: 'goto', caption: 'The console, signed in.', still: 'step-01.png' },
    { n: 2, kind: 'wait', caption: 'Need attention <counts> what & where.', still: 'step-02.png' },
  ],
  poster: 'step-02.png',
  budget: { seconds: 40, bytes: 1000 },
  ...over,
});

describe('renderWalkthroughStill', () => {
  it("renders the step's still with its caption as alt text and as a caption under it", () => {
    assert.equal(
      renderWalkthroughStill(manifest(), 1),
      '<figure class="walkthrough-still" data-walkthrough-still="quick-start" data-step="1">' +
        '<img src="/walkthroughs/quick-start/step-01.png" alt="The console, signed in." loading="lazy" />' +
        '<figcaption>The console, signed in.</figcaption></figure>',
    );
  });

  it('escapes the caption, so it cannot inject markup', () => {
    const html = renderWalkthroughStill(manifest(), 2);
    assert.match(html, /alt="Need attention &lt;counts&gt; what &amp; where\."/);
    assert.ok(!html.includes('<counts>'));
  });

  it('refuses a step the walkthrough does not hold, naming the steps it does', () => {
    assert.throws(() => renderWalkthroughStill(manifest(), 3), /has no step 3; its steps are 1 to 2/);
    assert.throws(() => renderWalkthroughStill(manifest(), 0), /has no step 0/);
  });

  it('refuses a manifest whose recording never passed the budget gate', () => {
    assert.throws(() => renderWalkthroughStill(manifest({ budget: undefined }), 1), /budget/);
  });
});

describe('stillStep', () => {
  it('reads a positive whole number', () => {
    assert.equal(stillStep('3'), 3);
    assert.equal(stillStep('10'), 10);
  });
  it('refuses anything else', () => {
    for (const raw of [undefined, '', '0', '-1', '1.5', 'two', '03']) assert.equal(stillStep(raw), null, String(raw));
  });
});

describe('findStills and stillProblems', () => {
  const a = renderWalkthroughStill(manifest(), 1);
  const b = renderWalkthroughStill(manifest(), 2);
  const page = `<ol><li>one${a}</li><li>two${b}</li></ol>`;

  it('finds every still in a built page, by id and step, verbatim, and no full embed', () => {
    assert.deepEqual(findStills(page), [
      { id: 'quick-start', step: 1, html: a },
      { id: 'quick-start', step: 2, html: b },
    ]);
    assert.deepEqual(findEmbeds(page), []);
  });

  it("passes a page whose stills are what the manifest renders, after the serializer's rewrite", () => {
    const serialized = page.replace(/ \/>/g, '>').replace(/&amp;/g, '&#x26;').replace(/&lt;/g, '&#x3C;');
    assert.notEqual(serialized, page);
    assert.equal(canonicalEmbed(serialized), canonicalEmbed(page));
    assert.deepEqual(stillProblems(serialized, () => manifest()), { count: 2, problems: [] });
  });

  it('flags a still whose caption has changed since it was rendered', () => {
    const recaptioned = manifest({ steps: [{ ...manifest().steps[0], caption: 'New words.' }, manifest().steps[1]] });
    assert.deepEqual(stillProblems(page, () => recaptioned).problems, [
      'still 1 of walkthrough "quick-start" is not what its shipped manifest renders (a stale cached render)',
    ]);
  });

  it('flags a still whose step a re-recording dropped, and one with no manifest', () => {
    const shorter = manifest({ steps: [manifest().steps[0]], poster: 'step-01.png' });
    assert.match(stillProblems(page, () => shorter).problems.join('\n'), /still 2 .* has no step 2; its steps are 1 to 1/);
    const missing = stillProblems(page, () => {
      throw new Error('ENOENT');
    });
    assert.equal(missing.problems.length, 2);
    assert.match(missing.problems[0], /cannot be re-rendered from the shipped manifest: ENOENT/);
  });
});

describe('scanStills', () => {
  const scan = (text) => scanStills(text.split('\n'));

  it('finds a still alone on its line, indented inside a list item, with its id and step', () => {
    assert.deepEqual(scan('1. Do it.\n\n   ::walkthrough-still{#quick-start step=3}\n'), [{ line: 3, id: 'quick-start', step: 3 }]);
    assert.deepEqual(scan('::walkthrough-still{#a step="12"}'), [{ line: 1, id: 'a', step: 12 }]);
  });

  it('reports a missing id or step as null', () => {
    assert.deepEqual(scan('::walkthrough-still{step=1}'), [{ line: 1, id: null, step: 1 }]);
    assert.deepEqual(scan('::walkthrough-still{#a}'), [{ line: 1, id: 'a', step: null }]);
    assert.deepEqual(scan('::walkthrough-still{#a step=two}'), [{ line: 1, id: 'a', step: null }]);
  });

  it('ignores a quote of the syntax in code', () => {
    assert.deepEqual(scan('```\n::walkthrough-still{#a step=1}\n```\nwrite `::walkthrough-still{#a step=1}`'), []);
  });

  it('is told apart from the full embed in both directions', () => {
    assert.deepEqual(scan('::walkthrough{#a}'), []);
    assert.deepEqual(scanDirectives(['::walkthrough-still{#a step=1}'], 'walkthrough'), []);
  });
});

// The plugin against a real page and its sidecar (find.md declares
// find-a-device-from-the-keyboard), with the manifest in a scratch public
// directory.
describe('remarkWalkthroughs on a still', () => {
  const page = join(docsRoot, 'user-guide/basics/find.md');
  const ID = 'find-a-device-from-the-keyboard';
  const m = (over = {}) => manifest({ id: ID, ...over });
  const still = (attributes) => ({
    type: 'root',
    children: [{ type: 'leafDirective', name: 'walkthrough-still', attributes, children: [] }],
  });
  const run = (publicDir, tree) => {
    const file = {
      path: page,
      fail(message) {
        throw new Error(message);
      },
    };
    remarkWalkthroughs({ publicDir })(tree, file);
    return tree.children[0];
  };
  const withManifest = (m) => {
    const dir = mkdtempSync(join(tmpdir(), 'walkthrough-still-'));
    mkdirSync(join(dir, 'walkthroughs', ID), { recursive: true });
    if (m) writeFileSync(join(dir, 'walkthroughs', ID, 'walkthrough.json'), JSON.stringify(m));
    return dir;
  };

  it('replaces the directive with the still, needing no video', () => {
    const node = run(withManifest(m()), still({ id: ID, step: '2' }));
    assert.equal(node.type, 'html');
    assert.equal(node.value, renderWalkthroughStill(m(), 2));
  });

  it('fails with no copied manifest, naming the make targets', () => {
    assert.throws(() => run(withManifest(null), still({ id: ID, step: '1' })), /has no .*walkthrough\.json; record it \(make walkthroughs ID=find-a-device-from-the-keyboard\)/);
  });

  it('fails on an id the page does not declare', () => {
    assert.throws(() => run(withManifest(m()), still({ id: 'nope', step: '1' })), /::walkthrough-still\{#nope\} has no matching entry in this page's walkthroughs sidecar/);
  });

  it('fails with no id', () => {
    assert.throws(() => run(withManifest(m()), still({ step: '1' })), /::walkthrough-still needs an id/);
  });

  it('fails on a step outside the walkthrough', () => {
    assert.throws(() => run(withManifest(m()), still({ id: ID, step: '3' })), /has no step 3; its steps are 1 to 2/);
  });

  it('fails with no step, or one that is not a step number', () => {
    for (const step of [undefined, '0', 'x']) {
      const attributes = step === undefined ? { id: ID } : { id: ID, step };
      assert.throws(() => run(withManifest(m()), still(attributes)), /needs a step number/);
    }
  });
});
