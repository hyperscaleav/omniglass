// Where a decision's page lives, and which decision an anchor of the old
// one-page log named (#3118). No Node imports: the decision log's index page
// runs oldAnchorTarget in the browser to send an old link on to its page.

/**
 * The page slug of a decision: adr-0050, and adr-1628-2 for ADR-1628.2.
 * @param {string} number as a heading writes it: 0050, 1628, 1628.2
 */
export function adrSlug(number) {
  return `adr-${number.replace('.', '-')}`;
}

/** The site path of the decision log; each decision's page sits under it. */
export const LOG_PATH = '/developer/architecture/decisions/';

/** Where the log lived before the nav restructure (#3145); its old URLs redirect. */
export const OLD_LOG_PATH = '/architecture/decisions/';

/** The site path of a decision's page. @param {string} number */
export function adrPath(number) {
  return `${LOG_PATH}${adrSlug(number)}/`;
}

/**
 * The decision an anchor of the old one-page log named (#adr-1628-<slug>), or
 * undefined. The anchor's digits are the number with a suffix's dot dropped
 * (#adr-16282-... was ADR-1628.2), so the plain number wins when both exist.
 * @param {string} hash the fragment, with or without its leading #
 * @param {Set<string> | string[]} numbers every number as a heading writes it
 * @returns {string | undefined}
 */
export function oldAnchorTarget(hash, numbers) {
  const known = numbers instanceof Set ? numbers : new Set(numbers);
  const m = /^#?adr-(\d{4,})(?:-|$)/.exec(hash);
  if (!m) return undefined;
  const digits = m[1];
  if (known.has(digits)) return digits;
  for (let k = 1; k < digits.length - 3; k++) {
    const n = `${digits.slice(0, -k)}.${digits.slice(-k)}`;
    if (known.has(n)) return n;
  }
  return undefined;
}
