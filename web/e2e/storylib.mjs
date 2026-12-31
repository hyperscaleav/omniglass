// @ts-check
// The pure core of a PR's story (#3360): the PR-body and title lint, the clip a
// story video writes into the body, and the splice that puts it there. Plain ESM with
// no dependencies, so story.mjs runs it with no build step on a laptop or a
// runner, and the web unit tests pin it (web/src/story.test.ts).
//
// A PR body opens with what a reader needs and folds the rest:
//
//   Two to four plain sentences: what changed, for whom, why it matters.
//
//   <!-- omniglass-demo-clip -->
//   (the story video's preview and its link, written by make story-publish)
//   <!-- /omniglass-demo-clip -->
//
//   **Needs you:** nothing
//   **Risk:** low, reversible
//
//   Closes #123
//
//   <details><summary>Details for reviewers</summary>
//   ... scope, proof, test output, docs, review, screenshots ...
//   </details>
//
// A PR with nothing to show (test-only, docs-only, internal) says so on a line
// of its own, `story: none (<reason>)`, in place of the clip.
import { CLIP_END, CLIP_START, cdnUrl, evidenceFiles, rawUrl } from './walkthroughpr.mjs';
import { PREVIEW, plural, videoName } from './walkthroughcore.mjs';

/** @typedef {import('./walkthroughcore.mjs').Manifest} Manifest */

// The limits on the summary, the plain sentences a PR opens with.
export const MAX_SENTENCES = 4;
export const MAX_WORDS = 80;
// The most non-blank lines a reader scrolls past before the fold, the clip
// block and comments not counted.
export const MAX_VISIBLE_LINES = 16;

const FENCE = /^[ \t]*(?:```|~~~)/;
const STORY_NONE = /^[ \t]*story:[ \t]*none[ \t]*\((.*)\)[ \t]*$/i;
const STORY_LINE = /^[ \t]*story:/i;
// A line that ends the summary: a heading, a label line, a link line, an
// image, HTML, a list, a fence, a table, a quote, or a rule.
const NOT_SUMMARY = /^[ \t]*(?:#|story:|\*\*|needs you:|risk:|closes\b|fixes\b|refs\b|resolves\b|!\[|<|[-*+][ \t]|\d+\.[ \t]|```|~~~|\||>|---)/i;

// `body` with what a reader does not see at first glance blanked to empty
// lines (so line numbers hold): HTML comments, the clip block, and every
// <details> fold. Returned as lines.
/** @param {string} body @returns {string[]} */
export function foldedLines(body) {
  const text = String(body ?? '').replace(/\r\n?/g, '\n');
  const blank = (/** @type {string} */ s) => s.replace(/[^\n]/g, '');
  let out = text.replace(/<!--[\s\S]*?-->/g, (c) => blank(c));
  // A fold can hold folds (the details hold a `make query-cost` table, which
  // folds its plan), so the innermost go first, until none is left.
  for (let before = ''; before !== out; ) {
    before = out;
    out = out.replace(/<details[\s>](?:(?!<details[\s>])[\s\S])*?<\/details>/gi, (c) => blank(c));
  }
  return out.split('\n');
}

// Whether `body` carries a story clip: a clip block with something in it.
/** @param {string} body @returns {boolean} */
export function hasClip(body) {
  const text = String(body ?? '');
  const a = text.indexOf(CLIP_START);
  const b = text.indexOf(CLIP_END);
  return a >= 0 && b > a && text.slice(a + CLIP_START.length, b).trim() !== '';
}

// The summary: the leading paragraph lines before anything that is not plain
// prose, joined with spaces.
/** @param {string} body @returns {string} */
export function summaryOf(body) {
  const lines = foldedLines(body);
  /** @type {string[]} */
  const kept = [];
  for (const line of lines) {
    if (!line.trim()) {
      if (kept.length) {
        // A blank line ends a paragraph; a second paragraph of prose is still
        // the summary only when the next non-blank line is prose too, which
        // the loop decides on its next pass.
        kept.push('');
      }
      continue;
    }
    if (NOT_SUMMARY.test(line)) break;
    kept.push(line.trim());
  }
  return kept.join(' ').replace(/\s+/g, ' ').trim();
}

// The sentences in `text`: runs ending in . ! or ? followed by a space or the
// end. A number like 1.5 or an abbreviation with no space after does not end one.
/** @param {string} text @returns {string[]} */
export function sentences(text) {
  return String(text)
    .split(/(?<=[.!?])\s+(?=\S)/)
    .map((s) => s.trim())
    .filter(Boolean);
}

// The words in `text`.
/** @param {string} text @returns {number} */
export function wordCount(text) {
  return String(text).split(/\s+/).filter(Boolean).length;
}

const BREAKING_LINE = /^[ \t]*(?:[-*][ \t]+)?(?:\*\*)?BREAKING[ -]CHANGE:/;
const TITLE_TYPE = /^([a-z]+(?:\([^)]*\))?)(!?):/;

// What is wrong when a PR's text tells a breaking change and its title does not
// (#4146), or null. The release notes are built from the title alone: a squash
// merge keeps the title and drops the text. A line in a code block is only shown.
/** @param {string} title @param {string} body @returns {string | null} */
export function breakingProblem(title, body) {
  const m = TITLE_TYPE.exec(String(title ?? ''));
  if (!m || m[2]) return null;
  let fenced = false;
  for (const line of String(body ?? '').split(/\r?\n/)) {
    if (FENCE.test(line)) fenced = !fenced;
    else if (!fenced && BREAKING_LINE.test(line)) {
      return `the text tells a breaking change and the title does not, so the release notes would leave it out; make the title "${m[1]}!${title.slice(m[1].length)}"`;
    }
  }
  return null;
}

// Words that hide which part of the product a title is about (#4505). Keep the
// list short, so a good title is never blocked.
export const VAGUE_WORDS = ['thing', 'things', 'something', 'stuff'];
// A listed word on its own, not one inside a longer word such as "nothing".
const VAGUE_WORD = new RegExp(`(?<![\\p{L}\\p{N}_])(?:${VAGUE_WORDS.join('|')})(?![\\p{L}\\p{N}_])`, 'iu');

// What is wrong when a PR's title has a vague word, or null. The rules for a
// title are in .claude/skills/contribute/references/titles-and-flows.md.
/** @param {string} title @returns {string | null} */
export function vagueTitleProblem(title) {
  const word = VAGUE_WORD.exec(String(title ?? ''))?.[0];
  if (!word) return null;
  return `the title says "${word}", which does not tell a reader which part of the product changed; name it (component, system, outpost, event rule, alarm), say what it does and the result, as in "a role on a location covers every system and component in that location" (.claude/skills/contribute/references/titles-and-flows.md)`;
}

// Every problem with a PR body, each naming its fix; empty when it passes.
/** @param {string} body @returns {string[]} */
export function checkBody(body) {
  /** @type {string[]} */
  const problems = [];
  const summary = summaryOf(body);
  if (!summary) {
    problems.push('open the body with two to four plain sentences: what changed, for whom, and why it matters');
  } else {
    const n = sentences(summary).length;
    if (n > MAX_SENTENCES) problems.push(`the summary has ${n} sentences; keep it to ${MAX_SENTENCES} and fold the rest under <details>`);
    const w = wordCount(summary);
    if (w > MAX_WORDS) problems.push(`the summary has ${w} words; keep it to ${MAX_WORDS} and fold the rest under <details>`);
    if (summary.includes('`')) problems.push('the summary names code (a backticked identifier); say what it does in plain words, and keep names for the details');
  }

  const visible = foldedLines(body);
  let fenced = false;
  let storyNone = false;
  let storyBad = false;
  for (const line of visible) {
    if (FENCE.test(line)) {
      fenced = !fenced;
      continue;
    }
    if (fenced) continue;
    if (STORY_LINE.test(line)) {
      const m = STORY_NONE.exec(line);
      if (m && m[1].trim()) storyNone = true;
      else storyBad = true;
    }
  }
  const clip = hasClip(body);
  if (storyBad) problems.push('a story line is story: none (<reason>); a recorded story is the clip make story-publish writes');
  if (!clip && !storyNone && !storyBad) {
    problems.push('no story video: record one (make story ID=<id>, then make story-publish PR=<n> ID=<id>), or say why there is none on a line of its own: story: none (<reason>)');
  }
  if (clip && storyNone) problems.push('the body has a story video and story: none; keep one');

  const text = visible.join('\n');
  if (!/^[ \t]*\*\*needs you:?\*\*:?|^[ \t]*needs you:/im.test(text)) problems.push('add a Needs you line: the decision you need from the reviewer, or nothing');
  if (!/^[ \t]*\*\*risk:?\*\*:?|^[ \t]*risk:/im.test(text)) problems.push('add a Risk line: one line, how risky and how reversible');

  const shown = visible.filter((l) => l.trim()).length;
  if (shown > MAX_VISIBLE_LINES) {
    problems.push(`${shown} lines show before the fold; keep it to ${MAX_VISIBLE_LINES} and move scope, proof and the rest under <details><summary>Details for reviewers</summary>`);
  }
  return problems;
}

// A video uploaded to GitHub (gh image): the one kind of video GitHub's page
// plays inline, with its own pause and scrub controls (its content security
// policy admits no other host for media).
const GITHUB_VIDEO = /^https:\/\/github\.com\/user-attachments\/assets\/[0-9a-f-]{36}$/;

// The clip a story writes into the PR body: its title linking the full video,
// then what plays inline, every repository URL pinned to the evidence commit
// `sha`. With `video` (a GitHub upload) that is the video itself, on a line of
// its own so GitHub renders its player; without, the animated preview (else
// the poster), which loops with no controls. No HTML and no fence, so it can
// never close its own block.
/** @param {{ repo: string, sha: string, headSha: string, m: Manifest, video?: string }} args @returns {string} */
export function storyClip({ repo, sha, headSha, m, video }) {
  evidenceFiles(m); // validates the id, stills and preview before any reaches a URL
  if (video !== undefined && !GITHUB_VIDEO.test(video)) {
    throw new Error(`video "${video}" is not a GitHub upload (https://github.com/user-attachments/assets/<id>)`);
  }
  const title = esc(m.title);
  const inline = video
    ? video
    : m.preview !== undefined
      ? `![${title}: animated preview](${rawUrl(repo, sha, `${m.id}/${PREVIEW}`)})`
      : `![${title}: poster](${rawUrl(repo, sha, `${m.id}/poster.png`)})`;
  const lines = [
    `**${title}** (${plural(m.steps.length, 'step')}, recorded from \`${String(headSha).slice(0, 7)}\`): [Watch the full video](${cdnUrl(repo, sha, `${m.id}/${videoName(m.id)}`)})`,
    '',
    inline,
  ];
  return lines.join('\n') + '\n';
}

/** @param {string} s @returns {string} */
function esc(s) {
  return String(s)
    .replace(/\r?\n|\r/g, ' ')
    .replace(/\\/g, '\\\\')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/([[\]])/g, '\\$1');
}

// `body` with `clip` between the clip markers: the block replaced when the
// body has one (each marker a line of its own, outside a fence), else added
// after the summary. A `story: none (...)` line is dropped, since the body now
// has a story. Throws on a clip that carries a marker, HTML or a fence, and on
// a body whose markers are unpaired, doubled or reversed.
/** @param {string} body @param {string} clip @returns {string} */
export function spliceClip(body, clip) {
  const c = String(clip).replace(/\s+$/, '');
  if (c.includes(CLIP_START) || c.includes(CLIP_END)) throw new Error('the clip carries a clip marker; refusing to edit the PR body');
  if (/<|^[ \t]*(?:```|~~~)/m.test(c)) throw new Error('the clip carries HTML or a code fence; refusing to edit the PR body');
  const text = String(body ?? '');
  const eol = text.includes('\r\n') ? '\r\n' : '\n';
  const lines = text.split(eol);
  /** @type {number[]} */
  const starts = [];
  /** @type {number[]} */
  const ends = [];
  /** @type {number[]} */
  const nones = [];
  let fenced = false;
  lines.forEach((line, i) => {
    if (FENCE.test(line)) {
      fenced = !fenced;
      return;
    }
    if (fenced) return;
    const t = line.trim();
    if (t === CLIP_START) starts.push(i);
    else if (t === CLIP_END) ends.push(i);
    else if (STORY_LINE.test(line)) nones.push(i);
  });
  const block = [CLIP_START, ...c.split(/\r?\n/), CLIP_END];
  /** @type {string[]} */
  let out;
  if (starts.length === 1 && ends.length === 1 && starts[0] < ends[0]) {
    out = [...lines.slice(0, starts[0]), ...block, ...lines.slice(ends[0] + 1)];
  } else if (starts.length + ends.length > 0) {
    throw new Error('the PR body has an unpaired, doubled or reversed clip marker line; fix it by hand, then publish again');
  } else {
    // After the summary: the first blank line after the first prose line (a
    // heading or a comment is not prose, so an issue's clip lands after its
    // Goal's sentences rather than under the heading).
    let at = lines.length;
    let seen = false;
    for (let i = 0; i < lines.length; i++) {
      if (lines[i].trim()) seen ||= !/^[ \t]*(?:#|<!--)/.test(lines[i]);
      else if (seen) {
        at = i;
        break;
      }
    }
    out = [...lines.slice(0, at), '', ...block, ...lines.slice(at)];
  }
  if (nones.length) {
    let inFence = false;
    out = out.filter((line) => {
      if (FENCE.test(line)) inFence = !inFence;
      return inFence || !STORY_LINE.test(line);
    });
  }
  return out.join(eol);
}
