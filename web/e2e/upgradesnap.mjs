// @ts-check
// Snapshot what an install answers, and compare two (#4163). Reads OMNIGLASS_SERVER and
// OG_OWNER_TOKEN (the owner sees every row), as web/e2e/probe/out/stack.env sets them.
//
//   node web/e2e/upgradesnap.mjs take <file.json>
//   node web/e2e/upgradesnap.mjs compare <before.json> <after.json>
import { readFileSync, writeFileSync } from 'node:fs';
import { compareSnapshots, isPaged, listPaths, rowsOf } from './upgradesnaplib.mjs';

const [mode, a, b] = process.argv.slice(2);
if (mode === 'take' && a) {
  const base = process.env.OMNIGLASS_SERVER;
  const token = process.env.OG_OWNER_TOKEN;
  if (!base || !token) throw new Error('upgradesnap: load web/e2e/probe/out/stack.env first');
  const headers = { Authorization: `Bearer ${token}` };
  const res = await fetch(`${base}/api/v1/openapi.json`, { headers });
  if (!res.ok) throw new Error(`upgradesnap: ${base}/api/v1/openapi.json answered ${res.status}`);
  const doc = await res.json();
  /** @type {import('./upgradesnaplib.mjs').Snapshot} */
  const snap = {};
  for (const p of listPaths(doc)) {
    const r = await fetch(`${base}/api/v1${p}`, { headers, signal: AbortSignal.timeout(30_000) });
    const body = await r.json().catch(() => null);
    snap[p] = { status: r.status, rows: rowsOf(body), paged: isPaged(doc.paths[p].get, body) };
  }
  writeFileSync(a, JSON.stringify(snap, null, 1));
  console.log(`upgradesnap: ${Object.keys(snap).length} lists, ${Object.values(snap).reduce((n, s) => n + s.rows.length, 0)} rows in ${a}`);
} else if (mode === 'compare' && a && b) {
  const lines = compareSnapshots(JSON.parse(readFileSync(a, 'utf8')), JSON.parse(readFileSync(b, 'utf8')));
  const paged = Object.entries(JSON.parse(readFileSync(a, 'utf8'))).filter(([, v]) => v.paged).map(([p]) => p);
  if (paged.length) console.log(`upgradesnap: read only in part, so check these by hand for lost rows: ${paged.join(', ')}`);
  console.log(lines.length ? lines.join('\n') : 'upgradesnap: nothing gone or changed');
} else {
  console.error('usage: upgradesnap.mjs take <file> | compare <before> <after>');
  process.exit(2);
}
