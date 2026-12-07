import { describe, it, expect } from "vitest";
import { cdnUrl, evidenceFiles, evidenceRef, evidenceRefsToPrune, rawUrl } from "../e2e/walkthroughpr.mjs";
import type { Manifest } from "../e2e/walkthroughcore.mjs";

// A PR's story evidence (#939, #3360): make story-publish commits a recording to
// the PR's own evidence ref (refs/walkthroughs/pr-<n>, never the PR branch, so
// nothing reaches main) and links it by commit SHA. Where it goes, which files
// it carries and the URLs that reach them are pure and pinned here.
const REPO = "hyperscaleav/omniglass";
const SHA = "0123456789abcdef0123456789abcdef01234567";

const manifest = (id: string, extra: Partial<Manifest> = {}): Manifest => ({
  id,
  title: `Title of ${id}`,
  description: `What ${id} shows.`,
  steps: [
    { n: 1, kind: "goto", caption: "Open the page.", still: "step-01.png" },
    { n: 2, kind: "click", caption: "Open one.", still: "step-02.png" },
  ],
  poster: "step-02.png",
  ...extra,
});

describe("where a PR's evidence is committed", () => {
  it("is the PR's own ref under refs/walkthroughs/, never a branch", () => {
    expect(evidenceRef(925)).toBe("refs/walkthroughs/pr-925");
    expect(evidenceRef(925).startsWith("refs/heads/")).toBe(false);
  });

  it("refuses a PR number that is not a positive integer", () => {
    expect(() => evidenceRef(0)).toThrow("PR number");
    expect(() => evidenceRef(-1)).toThrow("PR number");
    expect(() => evidenceRef(1.5)).toThrow("PR number");
    expect(() => evidenceRef(Number("x"))).toThrow("PR number");
  });
});

describe("which evidence refs the scheduled prune deletes", () => {
  const now = new Date("2026-10-23T00:00:00Z");
  const daysAgo = (d: number) => new Date(now.getTime() - d * 86_400_000).toISOString();
  const refs = ["refs/walkthroughs/pr-1", "refs/walkthroughs/pr-2", "refs/walkthroughs/pr-3", "refs/walkthroughs/pr-4"];

  it("deletes the ref of a PR closed more than the retention ago, and keeps a recently closed or open one", () => {
    const prs = [
      { number: 1, state: "closed", closed_at: daysAgo(31) },
      { number: 2, state: "closed", closed_at: daysAgo(29) },
      { number: 3, state: "open", closed_at: null },
      { number: 4, state: "closed", closed_at: daysAgo(400) },
    ];
    expect(evidenceRefsToPrune(refs, prs, now, 30)).toEqual(["refs/walkthroughs/pr-1", "refs/walkthroughs/pr-4"]);
  });

  it("keeps a ref whose PR it was not told about, and never touches a ref outside the evidence pattern", () => {
    const prs = [{ number: 9, state: "closed", closed_at: daysAgo(90) }];
    expect(evidenceRefsToPrune(["refs/walkthroughs/pr-1", "refs/heads/main", "refs/walkthroughs/pr-9x", "refs/walkthroughs/pr-9"], prs, now, 30)).toEqual([
      "refs/walkthroughs/pr-9",
    ]);
  });

  it("keeps a closed PR whose close time is missing or unreadable", () => {
    const prs = [
      { number: 1, state: "closed", closed_at: null },
      { number: 2, state: "closed", closed_at: "not a date" },
    ];
    expect(evidenceRefsToPrune(refs, prs, now, 30)).toEqual([]);
  });

  it("refuses a retention that is not a positive whole number of days", () => {
    expect(() => evidenceRefsToPrune(refs, [], now, 0)).toThrow("retention");
    expect(() => evidenceRefsToPrune(refs, [], now, 1.5)).toThrow("retention");
  });
});

describe("the files a walkthrough's evidence carries", () => {
  it("is the poster, every step's still and the video, each under the walkthrough's directory", () => {
    expect(evidenceFiles(manifest("a"))).toEqual(["a/poster.png", "a/step-01.png", "a/step-02.png", "a/a.mp4"]);
  });

  it("leads with the animated preview when the recording has one", () => {
    expect(evidenceFiles(manifest("a", { preview: "preview.webp" }))).toEqual([
      "a/preview.webp",
      "a/poster.png",
      "a/step-01.png",
      "a/step-02.png",
      "a/a.mp4",
    ]);
  });

  it("refuses a manifest whose id, stills or preview could escape the directory", () => {
    expect(() => evidenceFiles(manifest("../x"))).toThrow('walkthrough id "../x"');
    expect(() => evidenceFiles(manifest("a", { poster: "../../x.png" }))).toThrow("still");
    expect(() => evidenceFiles(manifest("a", { steps: [{ n: 1, kind: "goto", caption: "c", still: "/etc/passwd" }], poster: "step-01.png" }))).toThrow("still");
    expect(() => evidenceFiles(manifest("a", { preview: "../x.webp" }))).toThrow("preview");
  });
});

describe("the raw URL a still is embedded by", () => {
  it("pins an immutable commit SHA, never a branch", () => {
    expect(rawUrl(REPO, SHA, "a/poster.png")).toBe(
      `https://raw.githubusercontent.com/${REPO}/${SHA}/a/poster.png`,
    );
    expect(() => rawUrl(REPO, "main", "x.png")).toThrow("full commit SHA");
  });

  it("refuses a malformed repository", () => {
    expect(() => rawUrl("not a repo", SHA, "x.png")).toThrow("owner/name");
  });
});

describe("the CDN URL a video is linked by", () => {
  it("is jsDelivr at the immutable commit SHA, which serves an mp4 as video with range requests, so it seeks", () => {
    expect(cdnUrl(REPO, SHA, "a/a.mp4")).toBe(`https://cdn.jsdelivr.net/gh/${REPO}@${SHA}/a/a.mp4`);
  });

  it("refuses a branch, and a malformed repository", () => {
    expect(() => cdnUrl(REPO, "main", "a/a.mp4")).toThrow("full commit SHA");
    expect(() => cdnUrl("not a repo", SHA, "a/a.mp4")).toThrow("owner/name");
  });
});
