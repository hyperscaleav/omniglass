import { spawnSync } from "node:child_process";
import { readFileSync } from "node:fs";
import { dirname, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { describe, it, expect } from "vitest";
import { CLIP_END, CLIP_START } from "../e2e/walkthroughpr.mjs";
import {
  MAX_VISIBLE_LINES,
  breakingProblem,
  checkBody,
  hasClip,
  sentences,
  spliceClip,
  storyClip,
  summaryOf,
  vagueTitleProblem,
} from "../e2e/storylib.mjs";
import type { Manifest } from "../e2e/walkthroughcore.mjs";

const manifest = (extra: Partial<Manifest> = {}): Manifest => ({
  id: "pr-3360",
  title: "Open a PR a person can read",
  description: "What it shows.",
  steps: [
    { n: 1, kind: "goto", caption: "Open the page.", still: "step-01.png" },
    { n: 2, kind: "wait", caption: "It shows.", still: "step-02.png" },
  ],
  poster: "step-02.png",
  preview: "preview.webp",
  ...extra,
});

const SHA = "a".repeat(40);
const HEAD = "b".repeat(40);
const CLIP = storyClip({ repo: "o/r", sha: SHA, headSha: HEAD, m: manifest() });

const good = (top: string, middle = [CLIP_START, CLIP, CLIP_END].join("\n")) =>
  [
    top,
    "",
    middle,
    "",
    "**Needs you:** nothing",
    "**Risk:** low, reversible",
    "",
    "Closes #3360",
    "",
    "<details><summary>Details for reviewers</summary>",
    "",
    ...Array.from({ length: 40 }, (_, i) => `- detail ${i} with \`code\``),
    "",
    "</details>",
  ].join("\n");

const SUMMARY =
  "A PR now opens with a few plain sentences and a short video. Everything else is folded away. A reviewer gets the point in a minute.";

// The release notes are built from PR titles alone, so a breaking change the text
// tells and the title does not is left out of them (#4146).
describe("breakingProblem", () => {
  const LINE = "BREAKING CHANGE: the alarm field `old` is now `new`.";

  it("refuses a body that tells a breaking change under a title with no !", () => {
    const said = breakingProblem("fix: the alarm field has a new name", `Text.\n\n${LINE}\n`);
    expect(said).toContain('"fix!: the alarm field has a new name"');
  });

  it.each([
    ["inside a fold", `<details>\n\n${LINE}\n\n</details>`],
    ["in bold", "**BREAKING CHANGE:** a field is gone."],
    ["in a list", "- BREAKING CHANGE: a field is gone."],
    ["with a hyphen", "BREAKING-CHANGE: a field is gone."],
  ])("finds the line %s", (_where, body) => {
    expect(breakingProblem("feat: a new name", body)).not.toBeNull();
  });

  it("keeps a scope where it was", () => {
    expect(breakingProblem("feat(api): a new name", LINE)).toContain('"feat(api)!: a new name"');
  });

  it("passes a title with !, a body with no such line, and one that only shows it in a code block", () => {
    expect(breakingProblem("feat!: a new name", LINE)).toBeNull();
    expect(breakingProblem("feat(api)!: a new name", LINE)).toBeNull();
    expect(breakingProblem("feat: a new name", "Nothing breaks. No BREAKING CHANGE: here.")).toBeNull();
    expect(breakingProblem("docs: how to write one", `\`\`\`\n${LINE}\n\`\`\``)).toBeNull();
  });

  it("says nothing when no title is given, as when a body is checked by hand", () => {
    expect(breakingProblem("", LINE)).toBeNull();
  });
});

// A title with a word like "things" does not say which part of the product
// changed (#4505).
describe("vagueTitleProblem", () => {
  it.each(["thing", "things", "something", "stuff"])("refuses the word %s and names it", (word) => {
    const said = vagueTitleProblem(`fix: moving ${word} needs more rights`);
    expect(said).toContain(`"${word}"`);
    expect(said).toContain('"a role on a location covers every system and component in that location"');
  });

  it.each([
    ["a capital", "feat: Things move faster", "Things"],
    ["the end of the title", "fix: the outpost no longer drops stuff", "stuff"],
    ["a comma after it", "fix: say something, then stop", "something"],
    ["an apostrophe", "fix: a thing's name stays", "thing"],
    ["a breaking title", "feat(api)!: moving something needs more rights", "something"],
  ])("finds the word with %s", (_where, title, word) => {
    expect(vagueTitleProblem(title)).toContain(`"${word}"`);
  });

  it.each([
    "feat!: a role on a location covers every system and component in that location",
    "fix: the event rule form keeps the fire and clear criteria you didn't edit",
  ])("passes the clear title %s", (title) => {
    expect(vagueTitleProblem(title)).toBeNull();
  });

  it("passes a word that only holds a listed one", () => {
    expect(vagueTitleProblem("fix: nothing clears an alarm on anything, even after stuffing a rule with somethings_else")).toBeNull();
    expect(vagueTitleProblem("feat: everything a plaything or a stuffed outpost reports is kept")).toBeNull();
  });

  it("says nothing when no title is given", () => {
    expect(vagueTitleProblem("")).toBeNull();
  });
});

// The lint the pr-body check runs, with the title in env PR_TITLE.
describe("story.mjs lint", () => {
  const web = resolve(dirname(fileURLToPath(import.meta.url)), "..");
  const lint = (title: string) =>
    spawnSync(process.execPath, [resolve(web, "e2e/story.mjs"), "lint"], {
      encoding: "utf8",
      env: { ...process.env, PR_BODY: good(SUMMARY), PR_TITLE: title },
    });

  it("fails a vague title and names the word", () => {
    const run = lint("fix: moving things needs more rights");
    expect(run.status).toBe(1);
    expect(run.stderr).toContain('"things"');
  });

  it("passes a title that names the part of the product", () => {
    expect(lint("fix: moving a component needs the rights you would have after the move").status).toBe(0);
  });

  // The skip is the workflow's `if`, so the lint never runs on a bot's PR.
  it("is not run on a PR from Dependabot or release-please", () => {
    const workflow = readFileSync(resolve(web, "../.github/workflows/pr-body.yml"), "utf8");
    expect(workflow).toContain("github.event.pull_request.user.login != 'dependabot[bot]'");
    expect(workflow).toContain("!startsWith(github.event.pull_request.head.ref, 'release-please--')");
  });
});

describe("checkBody", () => {
  it("passes a body with a plain summary, a story clip, Needs you, Risk and folded details", () => {
    expect(checkBody(good(SUMMARY))).toEqual([]);
  });

  it("passes story: none with a reason in place of the clip", () => {
    expect(checkBody(good(SUMMARY, "story: none (test-only change)"))).toEqual([]);
  });

  it("refuses a body with no summary", () => {
    expect(checkBody(good("## Outcome")).join("\n")).toContain("open the body with two to four plain sentences");
  });

  it("refuses a summary of more than four sentences", () => {
    const long = "One. Two. Three. Four. Five.";
    expect(checkBody(good(long)).join("\n")).toContain("5 sentences");
  });

  it("counts a second prose paragraph as summary", () => {
    const two = "One thing changed. It helps.\n\nThree. Four. Five.";
    expect(checkBody(good(two)).join("\n")).toContain("5 sentences");
  });

  it("refuses a summary over the word limit", () => {
    const wordy = `${"word ".repeat(85).trim()}.`;
    expect(checkBody(good(wordy)).join("\n")).toContain("85 words");
  });

  it("refuses code in the summary but not in the folded details", () => {
    const problems = checkBody(good("The `calc_rule` table splits in two."));
    expect(problems.join("\n")).toContain("backticked identifier");
    expect(checkBody(good(SUMMARY)).join("\n")).not.toContain("backticked");
  });

  it("refuses a body with neither a story clip nor story: none", () => {
    expect(checkBody(good(SUMMARY, "")).join("\n")).toContain("no story video");
  });

  it("does not count an empty clip block as a story", () => {
    expect(checkBody(good(SUMMARY, `${CLIP_START}\n${CLIP_END}`)).join("\n")).toContain("no story video");
  });

  it("refuses story: none with no reason", () => {
    expect(checkBody(good(SUMMARY, "story: none")).join("\n")).toContain("story: none (<reason>)");
  });

  it("ignores a story line inside a comment or a fold", () => {
    const body = good(SUMMARY, "<!-- story: none (example) -->");
    expect(checkBody(body).join("\n")).toContain("no story video");
  });

  it("refuses a body with no Needs you or Risk line", () => {
    const body = good(SUMMARY).replace("**Needs you:** nothing\n", "").replace("**Risk:** low, reversible\n", "");
    const problems = checkBody(body).join("\n");
    expect(problems).toContain("Needs you");
    expect(problems).toContain("Risk");
  });

  it("refuses a long body left unfolded", () => {
    const body = good(SUMMARY).replace(/<\/?details[^>]*>/g, "");
    expect(checkBody(body).join("\n")).toContain(`keep it to ${MAX_VISIBLE_LINES}`);
  });

  it("reads a fold inside the details as part of the details", () => {
    const inner = ["<details><summary>Plan</summary>", "", "a plan", "", "</details>"];
    const nested = good(SUMMARY).replace("- detail 2 with", [...inner, "- detail 2 with"].join("\n"));
    expect(checkBody(nested)).toEqual([]);
    const unfolded = good(SUMMARY).replace("<details><summary>Details for reviewers</summary>", inner.join("\n"));
    expect(checkBody(unfolded).join("\n")).toContain("lines show before the fold");
  });

  it("reads the summary before the first heading, label or list", () => {
    expect(summaryOf(`${SUMMARY}\n\n## Scope\nmore`)).toBe(SUMMARY);
    expect(summaryOf(`<!-- a template note -->\n${SUMMARY}\n- a list`)).toBe(SUMMARY);
  });
});

describe("sentences", () => {
  it("does not split a decimal or a version", () => {
    expect(sentences("It waits 1.5 seconds. Then v2.3 retries.")).toHaveLength(2);
  });
});

describe("storyClip", () => {
  it("links the full video and plays the preview, pinned to the evidence commit", () => {
    expect(CLIP).toContain(`https://cdn.jsdelivr.net/gh/o/r@${SHA}/pr-3360/pr-3360.mp4`);
    expect(CLIP).toContain(`https://raw.githubusercontent.com/o/r/${SHA}/pr-3360/preview.webp`);
    expect(CLIP).toContain("recorded from `bbbbbbb`");
    expect(CLIP).not.toMatch(/</);
  });

  it("embeds an uploaded GitHub video on its own line, which GitHub plays with controls", () => {
    const video = "https://github.com/user-attachments/assets/0f1e2d3c-4b5a-6978-8a9b-0c1d2e3f4a5b";
    const c = storyClip({ repo: "o/r", sha: SHA, headSha: HEAD, m: manifest(), video });
    expect(c.split("\n")).toContain(video);
    expect(c).not.toContain("preview.webp");
    expect(c).toContain(`https://cdn.jsdelivr.net/gh/o/r@${SHA}/pr-3360/pr-3360.mp4`);
  });

  it("refuses a video URL that is not a GitHub upload", () => {
    expect(() => storyClip({ repo: "o/r", sha: SHA, headSha: HEAD, m: manifest(), video: "https://example.com/x.mp4" })).toThrow("user-attachments");
  });

  it("falls back to the poster with no preview", () => {
    const c = storyClip({ repo: "o/r", sha: SHA, headSha: HEAD, m: manifest({ preview: undefined }) });
    expect(c).toContain("/pr-3360/poster.png");
  });

  it("escapes a title that could open HTML or a link", () => {
    const c = storyClip({ repo: "o/r", sha: SHA, headSha: HEAD, m: manifest({ title: "<b>[x]</b>" }) });
    expect(c).toContain("&lt;b&gt;\\[x\\]&lt;/b&gt;");
  });
});

describe("spliceClip", () => {
  it("replaces only the block between the markers", () => {
    const body = `${SUMMARY}\n\n${CLIP_START}\nold\n${CLIP_END}\n\n**Risk:** low`;
    const out = spliceClip(body, "new clip");
    expect(out).toBe(`${SUMMARY}\n\n${CLIP_START}\nnew clip\n${CLIP_END}\n\n**Risk:** low`);
    expect(hasClip(out)).toBe(true);
  });

  it("adds the block after the summary when the body has none, and drops story: none", () => {
    const body = `${SUMMARY}\n\nstory: none (pending)\n\n**Risk:** low`;
    const out = spliceClip(body, "clip");
    expect(out).toBe(`${SUMMARY}\n\n${CLIP_START}\nclip\n${CLIP_END}\n\n\n**Risk:** low`);
  });

  it("puts an issue's repro clip after the Goal's sentences, not under its heading", () => {
    const body = "### Goal\n\nThe alarm never clears.\n\n### Spec\n\nsteps";
    expect(spliceClip(body, "clip")).toBe(`### Goal\n\nThe alarm never clears.\n\n${CLIP_START}\nclip\n${CLIP_END}\n\n### Spec\n\nsteps`);
  });

  it("keeps a story line quoted in a fence", () => {
    const body = `${SUMMARY}\n\n${CLIP_START}\n${CLIP_END}\n\n\`\`\`\nstory: none (example)\n\`\`\``;
    expect(spliceClip(body, "clip")).toContain("story: none (example)");
  });

  it("keeps CRLF line ends", () => {
    const body = `${SUMMARY}\r\n\r\n${CLIP_START}\r\nold\r\n${CLIP_END}\r\n`;
    expect(spliceClip(body, "new")).toBe(`${SUMMARY}\r\n\r\n${CLIP_START}\r\nnew\r\n${CLIP_END}\r\n`);
  });

  it("refuses a clip carrying HTML, a fence or a marker", () => {
    expect(() => spliceClip(SUMMARY, "<img>")).toThrow("HTML");
    expect(() => spliceClip(SUMMARY, "```\nx\n```")).toThrow("fence");
    expect(() => spliceClip(SUMMARY, CLIP_END)).toThrow("marker");
  });

  it("refuses a body with doubled or reversed markers", () => {
    expect(() => spliceClip(`${CLIP_END}\n${CLIP_START}`, "c")).toThrow("unpaired, doubled or reversed");
    expect(() => spliceClip(`${CLIP_START}\n${CLIP_START}\n${CLIP_END}`, "c")).toThrow("unpaired");
  });
});
