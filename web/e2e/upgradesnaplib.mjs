// @ts-check
// What an upgrade changed (#4163): two snapshots of the API's lists, compared. Pure, so it
// is unit-tested; upgradesnap.mjs does the reading.

/** @typedef {Record<string, { status: number, rows: Record<string, any>[], paged?: boolean }>} Snapshot */

// Fields that move by themselves while a lab runs, so a change in one says nothing. Named one
// by one: a changed setting (wait_seconds) or a changed past moment (acknowledged_at) is a loss.
const CLOCK = /^(updated|observed|read|computed|changed|newest|inputs_captured|inputs_changed|refresh_accepted)_at$|^last_(seen|hour|protocol|message|status)$|^last_.*_at$|^age(_seconds)?$/;

/**
 * The list routes of an API document that need nothing filled in.
 * @param {{ paths: Record<string, any> }} doc
 * @returns {string[]}
 */
export function listPaths(doc) {
  return Object.entries(doc.paths)
    .filter(([p, ops]) => ops.get && !p.includes('{') && !/stream|watch|download|export|oidc|healthz/.test(p) && !(ops.get.parameters ?? []).some((/** @type {any} */ q) => q.required))
    .map(([p]) => p)
    .sort();
}

/** @param {any} body @returns {Record<string, any>[]} the rows of a list answer, or none */
export function rowsOf(body) {
  const list = Array.isArray(body) ? body : body && typeof body === 'object' ? Object.values(body).find(Array.isArray) : undefined;
  return (list ?? []).filter((/** @type {any} */ r) => r && typeof r === 'object');
}

/**
 * Whether an answer may be only the first page: the route takes a limit, and the body does
 * not say that these rows are all of them.
 * @param {any} op the route's GET in the API document
 * @param {any} body
 */
export const isPaged = (op, body) => (op.parameters ?? []).some((/** @type {any} */ q) => q.name === 'limit') && body?.total !== rowsOf(body).length;

/** @param {Record<string, any>} r */
const idOf = (r) => String(r.id ?? r.name ?? r.key ?? '');
/** @param {Record<string, any>} r */
const nameOf = (r) => String(r.label || r.name || r.username || idOf(r));

/**
 * Lines a reader checks by eye: a route that stopped answering, a row that is gone, a field
 * that is gone or changed. New rows are not reported, since a release ships new ones.
 * @param {Snapshot} before
 * @param {Snapshot} after
 * @returns {string[]}
 */
export function compareSnapshots(before, after) {
  const out = [];
  for (const path of Object.keys(before).sort()) {
    const a = before[path];
    const b = after[path];
    if (!b) {
      out.push(`${path}: the route is gone`);
      continue;
    }
    if (a.status === 200 && b.status !== 200) {
      out.push(`${path}: answered 200, now ${b.status}`);
      continue;
    }
    const now = new Map(b.rows.map((r) => [idOf(r), r]));
    /** @type {Map<string, { n: number, eg: string }>} */
    const fields = new Map();
    for (const r of a.rows) {
      const id = idOf(r);
      if (!id) continue;
      const m = now.get(id);
      if (!m) {
        // A row missing from a page may only have moved to the next one.
        if (!a.paged && !b.paged) out.push(`${path}: gone: ${nameOf(r)}`);
        continue;
      }
      for (const [k, v] of Object.entries(r)) {
        if (CLOCK.test(k)) continue;
        const change = !(k in m) ? 'field gone' : JSON.stringify(m[k]) !== JSON.stringify(v) ? 'changed' : '';
        if (!change) continue;
        const seen = fields.get(`${k} ${change}`);
        if (seen) seen.n++;
        else fields.set(`${k} ${change}`, { n: 1, eg: nameOf(r) });
      }
    }
    for (const [what, { n, eg }] of fields) out.push(`${path}: ${what} on ${n} row(s), e.g. ${eg}`);
  }
  return out;
}
