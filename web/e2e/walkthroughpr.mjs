// @ts-check
// A PR's recorded evidence (#939, #3360): where a story video is committed and
// how it is reached. Plain ESM with no dependencies, so story.sh (make
// story-publish) and demo-prune.yml run it with no build step;
// web/e2e/walkthrough-pr.mjs is its command line, and web/src/walkthrough-pr.test.ts
// pins it. Its types are the JSDoc below, checked by tsc (web/tsconfig.json).
//
// - where the evidence is committed (#939): the PR's own ref,
//   refs/walkthroughs/pr-<n>, never the PR branch, so the PR head's checks are
//   untouched and a squash-merge carries none of it into main; a ref outside
//   refs/heads/ is not fetched by a default clone either, yet GitHub's raw host
//   and jsDelivr serve its commits by SHA like any other;
// - which files that commit carries for a recording, under <id>/: its animated
//   preview, poster, every step's still and mp4;
// - the URLs they are reached by, each pinned to the evidence commit's SHA,
//   never a ref: the raw host for the images that render inline (the preview,
//   an animated WebP, #937), and jsDelivr for the video, which it serves as
//   video/mp4 with range requests, so the browser's own player plays and seeks
//   it (GitHub plays no inline video a script can attach);
// - the edges of the clip block in a PR body, which make story-publish
//   replaces and nothing else touches (storylib.mjs spliceClip).

import { PREVIEW, checkId, checkPreview, checkStill, videoName } from './walkthroughcore.mjs';

/** @typedef {import('./walkthroughcore.mjs').Manifest} Manifest */

// The edges of the story clip in a PR body: only what lies between them is
// replaced, so the author's text around the block is never touched.
export const CLIP_START = '<!-- omniglass-demo-clip -->';
export const CLIP_END = '<!-- /omniglass-demo-clip -->';

const SHA = /^[0-9a-f]{40}$/;
const REPO = /^[A-Za-z0-9_.-]+\/[A-Za-z0-9_.-]+$/;
const FENCE = /^[ \t]*(?:```|~~~)/;

// The lines of `body` a reader sees as text: an HTML comment blanked out (its
// characters, not its newlines, so line numbers hold) and a fenced code
// block's lines dropped, so a tag quoted by the PR template or shown as an
// example is never read as the PR's own. Each entry is [line number, text].
/** @param {string} body @returns {[number, string][]} */
export function visibleLines(body) {
  const masked = String(body ?? '').replace(/<!--[\s\S]*?-->/g, (c) => c.replace(/[^\n]/g, ' '));
  /** @type {[number, string][]} */
  const out = [];
  let fenced = false;
  masked.split('\n').forEach((raw, i) => {
    const line = raw.replace(/\r$/, '');
    if (FENCE.test(line)) fenced = !fenced;
    else if (!fenced) out.push([i, line]);
  });
  return out;
}

// The ref PR `pr`'s evidence is committed to. Each run commits a fresh tree on
// top of the ref's last commit, so a renamed or deleted script leaves nothing
// behind while an older comment's SHA stays reachable.
/** @param {number} pr @returns {string} */
export function evidenceRef(pr) {
  if (!Number.isInteger(pr) || pr < 1) throw new Error(`PR number "${pr}" must be a positive integer`);
  return `refs/walkthroughs/pr-${pr}`;
}

// The evidence refs the scheduled prune (demo-prune.yml) deletes: those
// of PRs closed more than `days` ago. A ref outside refs/walkthroughs/pr-<n>,
// one whose PR is not in `prs`, an open PR's, and a closed PR's with no
// readable close time are all kept: the prune only ever deletes what it can
// prove is stale. A deleted ref's files go stale in its PR's comment.
/**
 * @param {string[]} refs
 * @param {{ number: number, state: string, closed_at: string | null }[]} prs
 * @param {Date} now
 * @param {number} days
 * @returns {string[]}
 */
export function evidenceRefsToPrune(refs, prs, now, days) {
  if (!Number.isInteger(days) || days < 1) throw new Error(`retention "${days}" must be a positive whole number of days`);
  const byNumber = new Map(prs.map((p) => [p.number, p]));
  const cutoff = now.getTime() - days * 86_400_000;
  return refs.filter((ref) => {
    const m = /^refs\/walkthroughs\/pr-([1-9][0-9]*)$/.exec(ref);
    const pr = m ? byNumber.get(Number(m[1])) : undefined;
    if (!pr || pr.state !== 'closed' || !pr.closed_at) return false;
    const closed = Date.parse(pr.closed_at);
    return Number.isFinite(closed) && closed < cutoff;
  });
}

// The files a passing walkthrough's evidence carries, as paths in the evidence
// commit's tree (each the recorder's file of that name under out/<id>/): the
// animated preview when the recording has one, the poster, every step's
// still, then the video.
/** @param {Manifest} m @returns {string[]} */
export function evidenceFiles(m) {
  const id = checkId(m.id);
  checkStill(id, m.poster);
  m.steps.forEach((s) => checkStill(id, s.still));
  if (m.preview !== undefined) checkPreview(id, m.preview);
  const names = [...(m.preview !== undefined ? [PREVIEW] : []), 'poster.png', ...m.steps.map((s) => s.still), videoName(id)];
  return names.map((f) => `${id}/${f}`);
}

/** @param {string} repo @param {string} sha */
function checkPin(repo, sha) {
  if (!REPO.test(repo)) throw new Error(`repository "${repo}" must be owner/name`);
  if (!SHA.test(sha)) throw new Error(`"${sha}" must be a full commit SHA (an immutable link, never a branch)`);
}

/** @param {string} path @returns {string} */
const encodePath = (path) => path.split('/').map(encodeURIComponent).join('/');

// The raw URL of `path` at commit `sha` of `repo` (owner/name).
/** @param {string} repo @param {string} sha @param {string} path @returns {string} */
export function rawUrl(repo, sha, path) {
  checkPin(repo, sha);
  return `https://raw.githubusercontent.com/${repo}/${sha}/${encodePath(path)}`;
}

// The jsDelivr URL of `path` at commit `sha` of `repo`: what a video is linked
// by, since jsDelivr serves a public repository's mp4 as video/mp4 with range
// requests (the raw host serves it as an octet stream, which a browser
// downloads rather than plays).
/** @param {string} repo @param {string} sha @param {string} path @returns {string} */
export function cdnUrl(repo, sha, path) {
  checkPin(repo, sha);
  return `https://cdn.jsdelivr.net/gh/${repo}@${sha}/${encodePath(path)}`;
}
