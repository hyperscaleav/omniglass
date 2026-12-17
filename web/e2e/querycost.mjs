// The query-cost gate (#3707): a PR that changes what the code asks of Postgres
// shows what it costs as the fleet grows (the table make query-cost prints), or
// says why not with a line of its own, `query-cost: none (<reason>)`. Pure
// functions, no I/O; the command line is query-cost.mjs, run by query-cost.yml.
import { visibleLines } from './walkthroughpr.mjs';

// The fewest items a pasted table may have been measured with. The sizes a plain
// test run uses are too small to show a slow plan or a compile.
export const FEWEST_ITEMS = 1000;

const EXEMPT = /^\s*query-cost:\s*none\b\s*(?:\((.*)\))?\s*$/i;
// The line querycost's report opens its table with: the sizes measured.
const MEASURED = /^\s*\|\s*\|\s*\d+ items\s*\|\s*(\d+) items\s*\|\s*$/;

// A changed line that asks something of the database: SQL, or a call that runs it.
const SQL = [
  /\bselect\b[\s\S]*\bfrom\b|\bselect pg_/i,
  /\binsert into\b|\bdelete from\b|\bupdate\s+[\w."]+(?:\s+\w+)?\s+set\b/i,
  /^\s*[`"]?\s*(?:from|(?:left |inner |cross |right )?join|where|group by|order by|with recursive)\s+\S/,
  /\bfor (?:no key )?update\b|\bfor (?:key )?share\b|\bpg_(?:try_)?advisory_/i,
  /\.(?:Query|QueryRow|Exec|SendBatch|CopyFrom)\((?!\))/, // not a URL's Query()
];
// In the storage package two more count: a later line of a statement, which
// elsewhere is as likely to be prose, and a loop, whose calls may ask once per
// item.
const IN_STORAGE = [
  /^\s*[`"]?\s*(?:on|and|or|having|limit|offset|returning|values|set)\s+\S/,
  /^\s*for\b.*\{\s*$/,
];

/** @param {string} p @returns {boolean} */
export const isMigration = (p) => /^db\/migrations\/.*\.sql$/.test(p);

// Go that ships: not a test, and not the test helpers.
/** @param {string} p @returns {boolean} */
const isShippedGo = (p) => p.endsWith('.go') && !p.endsWith('_test.go') && !/(?:^|\/)storagetest\//.test(p);

// The changed files that touch a query: a migration, or shipped Go with a
// changed line of SQL, or a changed loop in the storage package. A file too large for GitHub to give its patch counts when
// it is the storage package's.
/** @param {{ filename: string, patch?: string }[]} files @returns {string[]} */
export function queryFiles(files) {
  return files
    .filter((f) => {
      if (isMigration(f.filename)) return true;
      if (!isShippedGo(f.filename)) return false;
      const storage = f.filename.startsWith('internal/storage/');
      if (f.patch === undefined) return storage;
      return f.patch
        .split('\n')
        .filter((l) => /^[+-]/.test(l) && !/^[+-]\s*\/\//.test(l))
        .some((l) => [...SQL, ...(storage ? IN_STORAGE : [])].some((re) => re.test(l.slice(1))));
    })
    .map((f) => f.filename);
}

// The reason of the body's `query-cost: none (<reason>)` line, "" for none
// given, or null when there is no such line.
/** @param {string} body @returns {string | null} */
export function exemption(body) {
  for (const [, line] of visibleLines(body)) {
    const m = EXEMPT.exec(line);
    if (m) return (m[1] ?? '').trim();
  }
  return null;
}

// The larger size of each table in the body.
/** @param {string} body @returns {number[]} */
export function measured(body) {
  return visibleLines(body).flatMap(([, line]) => {
    const m = MEASURED.exec(line);
    return m ? [Number(m[1])] : [];
  });
}

/**
 * @param {{ body: string, files: { filename: string, patch?: string }[] }} a
 * @returns {{ ok: boolean, message: string }}
 */
export function check({ body, files }) {
  const touched = queryFiles(files);
  if (!touched.length) return { ok: true, message: 'query-cost: the PR changes no query' };
  const sizes = measured(body);
  if (sizes.some((n) => n >= FEWEST_ITEMS)) return { ok: true, message: `query-cost: measured with ${Math.max(...sizes)} items` };
  const reason = exemption(body);
  if (reason) return { ok: true, message: `query-cost: none (${reason})` };
  const named = touched.slice(0, 5).join(', ') + (touched.length > 5 ? ` and ${touched.length - 5} more` : '');
  let why = 'its body shows no measurement';
  if (reason === '') why = 'its `query-cost: none ()` line gives no reason';
  else if (sizes.length) why = `its measurement used ${Math.max(...sizes)} items, and ${FEWEST_ITEMS} is the fewest that shows a slow query`;
  return {
    ok: false,
    message:
      `query-cost: this PR changes what it asks of the database (${named}), and ${why}. ` +
      'Either run make query-cost and paste its table into the PR body, outside a code fence, ' +
      'or add a line of its own to the body: query-cost: none (<why the cost cannot matter, such as a path that runs once>).',
  };
}
