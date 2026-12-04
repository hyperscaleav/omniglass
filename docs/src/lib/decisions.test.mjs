// Unit tests for the decision log's files (decisions.mjs): the parse, the
// checks the pages and the index are built from, and the old-anchor resolution
// the index page redirects by. Run by `pnpm test` and first in `pnpm build`.
import assert from 'node:assert/strict';
import { describe, it } from 'node:test';
import { LEGACY_ADR_MAX, adrPath, adrSlug, oldAnchorTarget, parseDecisions, parseFragment, plainInline } from './decisions.mjs';

const frag = (name, text) => ({ name, text });

describe('parseFragment', () => {
  it('reads the frontmatter value forms and trims the body', () => {
    const f = parseFragment(
      '2026-10-24-x.md',
      '---\ntitle: "A `code` title: with a colon"\ndate: 2026-10-24\nrefs: [12, 34]\nsummary: \'It\'\'s quoted\'\n---\n\n\nBody line.\n\n',
    );
    assert.deepEqual(f.data, {
      title: 'A `code` title: with a colon',
      date: '2026-10-24',
      refs: [12, 34],
      summary: "It's quoted",
    });
    assert.equal(f.body, 'Body line.');
  });

  it('accepts CRLF line endings', () => {
    const f = parseFragment('a.md', '---\r\ntitle: T\r\n---\r\nBody\r\n');
    assert.equal(f.data.title, 'T');
    assert.equal(f.body, 'Body');
  });

  for (const [why, text, msg] of [
    ['no opening fence', 'title: T\n---\nBody', /must open with a --- frontmatter fence/],
    ['an unclosed fence', '---\ntitle: T\nBody', /never closes/],
    ['a line that is not key: value', '---\ntitle T\n---\nBody', /line 2 .*not a "key: value" line/],
    ['a duplicate key', '---\ntitle: A\ntitle: B\n---\nBody', /duplicate key "title"/],
    ['a list of non-integers', '---\nrefs: ["a"]\n---\nBody', /refs .*integers/],
    ['a list with a decimal', '---\nrefs: [1.0]\n---\nBody', /refs .*integers/],
    ['a list with an exponent', '---\nrefs: [1e3]\n---\nBody', /refs .*integers/],
    ['a list with a leading zero', '---\nrefs: [01]\n---\nBody', /refs .*integers/],
    ['a number too long to be an issue', '---\nrefs: [1234567890]\n---\nBody', /refs .*integers/],
    ['a line separator in a value', '---\ntitle: A\u2028B\n---\nBody', /line 2 .*control character/],
    ['a lone carriage return in a value', '---\ntitle: A\rB\n---\nBody', /line 2 .*control character/],
    ['a newline escaped into a string', '---\ntitle: "First\\nline two"\n---\nBody', /title .*control character/],
    ['an empty body', '---\ntitle: T\n---\n\n', /empty body/],
  ]) {
    it(`refuses ${why}, naming the file`, () => {
      assert.throws(() => parseFragment('bad.md', text), (err) => {
        assert.match(err.message, /bad\.md/);
        assert.match(err.message, msg);
        return true;
      });
    });
  }
});

describe('parseDecisions', () => {
  const adr = (n, title, extra = {}) =>
    frag(
      `adr-${n}-${extra.slug ?? 'x'}.md`,
      `---\ntitle: ${JSON.stringify(title)}\ndate: ${extra.date ?? '2026-06-27'}\nstatus: ${JSON.stringify(extra.status ?? 'Accepted')}\nsummary: ${JSON.stringify(extra.summary ?? 'One line about ' + n)}\n---\n\n- **Date:** ${extra.date ?? '2026-06-27'} | **Status:** Accepted | **Pages:** none\n- **Decision:** ${n}.\n`,
    );

  it('reads each file into its number, page slug, fields and body, in number order', () => {
    const out = parseDecisions([adr('0002', 'Second', { status: 'Superseded by [ADR-0001](/developer/architecture/decisions/adr-0001/)' }), adr('0001', 'First')]);
    assert.deepEqual(
      out.map((d) => [d.number, d.slug, d.data.title, d.data.status]),
      [
        ['0001', 'adr-0001', 'First', 'Accepted'],
        ['0002', 'adr-0002', 'Second', 'Superseded by [ADR-0001](/developer/architecture/decisions/adr-0001/)'],
      ],
    );
    assert.match(out[0].body, /^- \*\*Date:\*\* 2026-06-27/);
  });

  it('refuses two files that take the same number, naming both', () => {
    assert.throws(
      () => parseDecisions([adr('0002', 'Mine', { slug: 'mine' }), adr('0002', 'Theirs', { slug: 'theirs' })]),
      (err) => {
        assert.match(err.message, /ADR-0002/);
        assert.match(err.message, /adr-0002-mine\.md/);
        assert.match(err.message, /adr-0002-theirs\.md/);
        assert.match(err.message, /make adr-renumber FROM=0002 TO=<its issue number>/);
        assert.match(err.message, /the legacy range is closed/);
        return true;
      },
    );
  });

  for (const [why, f, msg] of [
    ['a file name that is not adr-NNNN-<slug>.md', frag('adr-12-x.md', '---\ntitle: T\ndate: 2026-06-27\nstatus: A\nsummary: S\n---\nB'), /adr-NNNN-<slug>\.md/],
    ['a missing summary', frag('adr-0001-x.md', '---\ntitle: T\ndate: 2026-06-27\nstatus: A\n---\nB'), /needs a summary/],
    ['an unknown key', frag('adr-0001-x.md', '---\ntitle: T\ndate: 2026-06-27\nstatus: A\nsummary: S\nnumber: 1\n---\nB'), /unknown key "number"/],
    ['a directive in a body', frag('adr-0001-x.md', '---\ntitle: T\ndate: 2026-06-27\nstatus: A\nsummary: S\n---\n- **Date:** 2026-06-27\n\n::walkthrough{#x}'), /adr-0001-x\.md.*directive/],
  ]) {
    it(`refuses ${why}`, () => {
      assert.throws(() => parseDecisions([f]), msg);
    });
  }
});

describe('issue-numbered decisions', () => {
  const adrN = (num, title, refs, extra = '') =>
    frag(
      `adr-${num}-${title.toLowerCase().replace(/[^a-z0-9]+/g, '-')}.md`,
      `---\ntitle: ${JSON.stringify(title)}\ndate: 2026-10-24\nstatus: Accepted\nsummary: "S"\n${refs === undefined ? '' : `refs: [${refs.join(', ')}]\n`}${extra}---\n\n- **Date:** 2026-10-24 | **Status:** Accepted\n`,
    );

  it('numbers a decision past the legacy range by its issue, its refs naming it', () => {
    const out = parseDecisions([adrN('0162', 'Last legacy'), adrN('990011', 'By issue', [990011, 1095])]);
    assert.deepEqual(out.map((d) => d.number), ['0162', '990011']);
    assert.equal(LEGACY_ADR_MAX, 163);
  });

  it('refuses an issue-numbered decision whose refs do not name its number', () => {
    assert.throws(() => parseDecisions([adrN('990011', 'Mismatch', [990010])]), /adr-990011-mismatch\.md: ADR-990011 is numbered by its issue, so its refs must include 990011/);
    assert.throws(() => parseDecisions([adrN('990011', 'No refs')]), /refs must include 990011/);
  });

  it('orders legacy and issue numbers by value, a suffix after its issue, each on its own page', () => {
    const out = parseDecisions([
      adrN('9900100', 'Five digits', [9900100]),
      adrN('990011.2', 'Second on the issue', [990011]),
      adrN('990011', 'First on the issue', [990011]),
      adrN('0163', 'Legacy'),
    ]);
    assert.deepEqual(
      out.map((d) => d.slug),
      ['adr-0163', 'adr-990011', 'adr-990011-2', 'adr-9900100'],
    );
  });

  it('refuses two files holding one suffixed number, naming both', () => {
    assert.throws(
      () => parseDecisions([adrN('990011', 'First', [990011]), frag('adr-990011.2-mine.md', adrN('990011.2', 'Mine', [990011]).text), frag('adr-990011.2-theirs.md', adrN('990011.2', 'Theirs', [990011]).text)]),
      (err) => {
        assert.match(err.message, /ADR-990011\.2 is taken by both adr-990011\.2-mine\.md and adr-990011\.2-theirs\.md/);
        assert.match(err.message, /make adr-renumber FROM=990011\.2 TO=990011\.3 FILE=/);
        return true;
      },
    );
  });

  for (const [why, f, msg] of [
    ['a number not written in four digits', adrN('163', 'Short', []), /adr-NNNN-<slug>\.md/],
    ['a zero-padded issue number', adrN('01100', 'Padded', [990011]), /adr-NNNN-<slug>\.md/],
    ['a suffix of one', adrN('990011.1', 'One', [990011]), /adr-NNNN-<slug>\.md/],
    ['a suffix on a legacy number', adrN('0100.2', 'Legacy suffix'), /a legacy number takes no suffix/],
  ]) {
    it(`refuses ${why}`, () => {
      assert.throws(() => parseDecisions([f]), msg);
    });
  }
});

describe('pages and old anchors', () => {
  it('gives a decision a page, a suffix a dash', () => {
    assert.equal(adrSlug('0050'), 'adr-0050');
    assert.equal(adrSlug('1628.2'), 'adr-1628-2');
    assert.equal(adrPath('1628.12'), '/developer/architecture/decisions/adr-1628-12/');
  });

  const numbers = new Set(['0050', '1628', '1628.2', '16282', '3040.12']);
  for (const [hash, want] of [
    ['#adr-0050-health-is-a-recorded-transition', '0050'],
    ['adr-1628-the-servers-platform-component', '1628'],
    ['#adr-16282-a-number-that-exists-wins-over-a-suffix', '16282'],
    ['#adr-304012-two-digit-suffix', '3040.12'],
    ['#adr-0050', '0050'],
    ['#adr-9999-no-such-decision', undefined],
    ['#adr-005-too-short', undefined],
    ['#how-it-works', undefined],
    ['', undefined],
  ]) {
    it(`resolves ${hash || 'an empty hash'} to ${want}`, () => {
      assert.equal(oldAnchorTarget(hash, numbers), want);
    });
  }
  it('resolves a suffix whose dotless digits name no decision', () => {
    assert.equal(oldAnchorTarget('#adr-16282-x', ['1628', '1628.2']), '1628.2');
  });

  it('reduces a title to its words', () => {
    assert.equal(plainInline('The `agent` principal is **deferred**, see [ADR-0001](/x/)'), 'The agent principal is deferred, see ADR-0001');
  });
});
