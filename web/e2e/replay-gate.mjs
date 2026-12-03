// The one-stack replay's gate (#3077): read the digest a probe run wrote and
// exit 1 when any walkthrough failed or never finished, naming each. The probe
// itself never fails on a finding (probe.sh); this is the command that does,
// for a run whose point is that every walkthrough passes on one stack.
//
//   node web/e2e/replay-gate.mjs <digest.json>
import { readFile } from 'node:fs/promises';
import { replayProblems } from './digestlib.mjs';

const [file] = process.argv.slice(2);
if (!file) {
  console.error('usage: node web/e2e/replay-gate.mjs <digest.json>');
  process.exit(2);
}
const problems = replayProblems(JSON.parse(await readFile(file, 'utf8')));
for (const p of problems) console.error(`replay: ${p}`);
if (problems.length) process.exit(1);
console.log('replay: every walkthrough passed on one stack');
