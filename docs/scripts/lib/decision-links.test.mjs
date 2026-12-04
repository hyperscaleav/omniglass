import assert from 'node:assert/strict';
import test from 'node:test';
import { brokenDecisionLink, brokenDecisionLinks, decisionHrefs } from './decision-links.mjs';
import { OLD_LOG_PATH } from '../../src/lib/adr-paths.mjs';

const pages = new Set(['adr-0001', 'adr-1628-2']);

test('decisionHrefs reads links into the log, local and absolute, and old in-page anchors', () => {
  const html =
    '<a href="/developer/architecture/decisions/adr-0001/">a</a><a href="https://docs.omniglass.hyperscaleav.com/developer/architecture/decisions/adr-1628-2/">b</a>' +
    '<a href="/architecture/other/">c</a><a href="#adr-0001-a-title">d</a><a href="#local">e</a><a href="https://example.test/architecture/decisions/x/">f</a>';
  assert.deepEqual(decisionHrefs(html), ['/developer/architecture/decisions/adr-0001/', '/developer/architecture/decisions/adr-1628-2/', '#adr-0001-a-title']);
});

test('a link to a built ADR page, the index, or a heading on the index lands', () => {
  for (const href of [
    '/developer/architecture/decisions/adr-0001/',
    '/developer/architecture/decisions/adr-1628-2/index.html',
    '/developer/architecture/decisions/adr-0001/#context',
    '/developer/architecture/decisions/',
    '/developer/architecture/decisions/#how-it-works',
  ]) {
    assert.equal(brokenDecisionLink(href, pages), undefined, href);
  }
});

test('a link to a page that was not built, or an old anchor, is named', () => {
  assert.match(brokenDecisionLink('/developer/architecture/decisions/adr-0002/', pages) ?? '', /no ADR page adr-0002/);
  assert.match(brokenDecisionLink('/developer/architecture/decisions/adr-1628.2/', pages) ?? '', /no ADR page adr-1628\.2/);
  assert.match(brokenDecisionLink('/developer/architecture/decisions/adr-0001', pages) ?? '', /not an ADR page/);
  assert.match(brokenDecisionLink('/developer/architecture/decisions/adr-0001/extra/', pages) ?? '', /not an ADR page/);
  assert.match(brokenDecisionLink('/developer/architecture/decisions/#adr-0001-a-title', pages) ?? '', /old one-page log/);
  assert.match(brokenDecisionLink('#adr-0001-a-title', pages) ?? '', /old one-page log/);
});

test('a link to the log at its old path is named, though the old path redirects (#3145)', () => {
  assert.deepEqual(decisionHrefs(`<a href="${OLD_LOG_PATH}adr-0001/">a</a>`), [`${OLD_LOG_PATH}adr-0001/`]);
  assert.match(brokenDecisionLink(`${OLD_LOG_PATH}adr-0001/`, pages) ?? '', /the decision log moved/);
});

test('a relative link to an ADR page is refused, so every ADR link is absolute', () => {
  const html = '<a href="../adr-1628-2/">a</a><a href="adr-0001/">b</a><a href="https://github.com/x/decisions/adr-0001-x.md">c</a>';
  assert.deepEqual(decisionHrefs(html), ['../adr-1628-2/', 'adr-0001/']);
  assert.match(brokenDecisionLink('../adr-1628-2/', pages) ?? '', /relative link to an ADR page/);
  assert.match(brokenDecisionLink('adr-0001/', pages) ?? '', /relative link to an ADR page/);
});

test('brokenDecisionLinks lists each broken link with its reason', () => {
  const html = '<a href="/developer/architecture/decisions/adr-0001/">ok</a><a href="/developer/architecture/decisions/adr-0009/">bad</a>';
  assert.deepEqual(brokenDecisionLinks(html, pages), ['/developer/architecture/decisions/adr-0009/ (no ADR page adr-0009 was built)']);
});
