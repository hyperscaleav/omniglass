// The command line of storylib.mjs (#3360). No dependencies and no build step:
//
//   node web/e2e/story.mjs lint [body-file]
//       the PR-body lint: the body (the file, else env PR_BODY) opens with a plain summary,
//       carries a story clip or story: none (<reason>), a Needs you and a Risk
//       line, and folds the rest; with env PR_TITLE, the title has no vague word
//       (such as "things") and has a ! when the body tells a BREAKING CHANGE;
//       prints each problem and exits 1 on any
//   node web/e2e/story.mjs clip <walkthrough.json>
//       the clip a story writes into the PR body, from its manifest and env
//       REPO, SHA (the evidence commit), HEAD_SHA (the commit recorded) and,
//       when the video was uploaded to GitHub, VIDEO (its URL, played inline)
//   node web/e2e/story.mjs splice <body-file> <clip-file>
//       the body with the clip between its markers, on stdout
import { readFileSync } from 'node:fs';
import { breakingProblem, checkBody, spliceClip, storyClip, vagueTitleProblem } from './storylib.mjs';

const [mode, ...args] = process.argv.slice(2);
try {
  if (mode === 'lint' && args.length <= 1) {
    const body = args.length ? readFileSync(args[0], 'utf8') : (process.env.PR_BODY ?? '');
    const title = process.env.PR_TITLE ?? '';
    const titleProblems = [breakingProblem(title, body), vagueTitleProblem(title)].filter((p) => p !== null);
    const problems = [...checkBody(body), ...titleProblems];
    if (problems.length) {
      console.error('The PR title or body needs work (see .github/pull_request_template.md and the /ship-slice skill):');
      for (const p of problems) console.error(`- ${p}`);
      process.exit(1);
    }
    console.log('The PR body opens plain, carries its story, and folds the rest.');
  } else if (mode === 'clip' && args.length === 1) {
    const m = JSON.parse(readFileSync(args[0], 'utf8'));
    const { REPO, SHA, HEAD_SHA, VIDEO } = process.env;
    if (!REPO || !/^[0-9a-f]{40}$/.test(SHA ?? '') || !/^[0-9a-f]{40}$/.test(HEAD_SHA ?? '')) throw new Error('set REPO, SHA and HEAD_SHA (full commit SHAs)');
    process.stdout.write(storyClip({ repo: REPO, sha: /** @type {string} */ (SHA), headSha: /** @type {string} */ (HEAD_SHA), m, video: VIDEO || undefined }));
  } else if (mode === 'splice' && args.length === 2) {
    process.stdout.write(spliceClip(readFileSync(args[0], 'utf8'), readFileSync(args[1], 'utf8')));
  } else {
    console.error('usage: node web/e2e/story.mjs lint [body-file] | clip <walkthrough.json> | splice <body-file> <clip-file>');
    process.exit(2);
  }
} catch (e) {
  console.error(`story: ${e instanceof Error ? e.message : e}`);
  process.exit(1);
}
