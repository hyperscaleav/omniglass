// The command line of querycost.mjs (#3707), run by query-cost.yml:
//
//   node web/e2e/query-cost.mjs
//       env PR_BODY, PR_NUMBER, GH_TOKEN, GITHUB_REPOSITORY; reads the PR's
//       changed files through the gh CLI, prints the result, exits 1 when the PR
//       changes a query and shows no measurement.
import { execFileSync } from 'node:child_process';
import { check } from './querycost.mjs';

const out = execFileSync(
  'gh',
  ['api', '--paginate', '--slurp', `repos/${process.env.GITHUB_REPOSITORY}/pulls/${process.env.PR_NUMBER}/files?per_page=100`],
  { encoding: 'utf8', maxBuffer: 1 << 28 },
);
const result = check({ body: process.env.PR_BODY ?? '', files: JSON.parse(out).flat() });
(result.ok ? console.log : console.error)(result.message);
process.exit(result.ok ? 0 : 1);
