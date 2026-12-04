// @ts-check
// The pure half of check-decision-links.mjs (#1096, #3118): every link a built
// page aims into the decision log, and which of them land on no built page.

const LOG = '/architecture/decisions/';
const SITE = 'https://docs.omniglass.hyperscaleav.com';
// A relative href naming an ADR page (adr-3118-2/, ../adr-0050/): neither this
// check nor make adr-renumber can follow one, so every ADR link is absolute.
const relativeAdr = /^(?![a-z]+:|\/)(?:[^#]*\/)?adr-\d{4,}/;

/**
 * Every href in the built page that points into the decision log: a path under
 * /architecture/decisions/ (on this site, or its absolute https form), and an
 * in-page #adr-... anchor, which only the old one-page log ever resolved.
 * @param {string} html
 * @returns {string[]}
 */
export function decisionHrefs(html) {
  const out = [];
  for (const m of html.matchAll(/\shref="([^"]*)"/g)) {
    const href = m[1].replaceAll('&#38;', '&').replaceAll('&amp;', '&');
    const local = href.startsWith(SITE + '/') ? href.slice(SITE.length) : href;
    if (local.startsWith(LOG) || local.startsWith('#adr-') || relativeAdr.test(local)) out.push(local);
  }
  return out;
}

/**
 * Why `href` (from decisionHrefs) lands on no built page, or undefined when it
 * does. `pages` holds the ADR page slugs the build wrote (adr-0050, adr-1628-2).
 * @param {string} href
 * @param {Set<string>} pages
 * @returns {string | undefined}
 */
export function brokenDecisionLink(href, pages) {
  if (relativeAdr.test(href)) return 'a relative link to an ADR page: write it absolute, /architecture/decisions/adr-NNNN/';
  const hash = href.indexOf('#');
  const path = hash < 0 ? href : href.slice(0, hash);
  const frag = hash < 0 ? '' : decodeURIComponent(href.slice(hash + 1));
  if (path === '' || path === LOG || path === LOG + 'index.html') {
    return frag.startsWith('adr-') ? 'an anchor of the old one-page log: link the ADR page, /architecture/decisions/adr-NNNN/' : undefined;
  }
  const m = /^([^/]+)\/(?:index\.html)?$/.exec(path.slice(LOG.length));
  if (!m) return 'not an ADR page: an ADR page is /architecture/decisions/adr-NNNN/ (adr-NNNN-2/ for ADR-NNNN.2)';
  return pages.has(m[1]) ? undefined : `no ADR page ${m[1]} was built`;
}

/**
 * Every link in the built page that lands on no built page, with the reason.
 * @param {string} html
 * @param {Set<string>} pages
 * @returns {string[]}
 */
export function brokenDecisionLinks(html, pages) {
  return decisionHrefs(html).flatMap((href) => {
    const why = brokenDecisionLink(href, pages);
    return why ? [`${href} (${why})`] : [];
  });
}
