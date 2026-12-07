// The command line of walkthroughpr.mjs (#939, #3360). No dependencies, no
// build step:
//
//   node web/e2e/walkthrough-pr.mjs ref <pr>
//       the ref a PR's story evidence is committed to
//   node web/e2e/walkthrough-pr.mjs files <manifest.json>
//       the files a passing recording's evidence carries, one per line, each a
//       path both under its recorder's out/ and in the evidence commit's tree;
//       a manifest with no budget mark (a recording that never passed) is refused
//   node web/e2e/walkthrough-pr.mjs prune <days> < state.json
//       the evidence refs to delete, one per line, from {"refs": [...], "prs":
//       [{number, state, closed_at}, ...]} on stdin: those of PRs closed more
//       than <days> ago (demo-prune.yml)
import { readFileSync } from 'node:fs';
import { evidenceFiles, evidenceRef, evidenceRefsToPrune } from './walkthroughpr.mjs';

/** @param {string[]} argv @returns {number} */
function main([mode, ...args]) {
  switch (mode) {
    case 'ref':
      console.log(evidenceRef(Number(args[0])));
      return 0;
    case 'files': {
      const m = JSON.parse(readFileSync(args[0], 'utf8'));
      if (!m.budget) throw new Error(`${m.id}: the manifest has no budget mark, so its recording never passed; record it again`);
      console.log(evidenceFiles(m).join('\n'));
      return 0;
    }
    case 'prune': {
      const { refs, prs } = JSON.parse(readFileSync(0, 'utf8'));
      const doomed = evidenceRefsToPrune(refs, prs, new Date(), Number(args[0]));
      if (doomed.length) console.log(doomed.join('\n'));
      return 0;
    }
    default:
      console.error('usage: walkthrough-pr.mjs ref <pr> | files <manifest.json> | prune <days>');
      return 2;
  }
}

try {
  process.exitCode = main(process.argv.slice(2));
} catch (e) {
  console.error(e instanceof Error ? e.message : String(e));
  process.exitCode = 1;
}
