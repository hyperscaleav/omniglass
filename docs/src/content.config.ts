import { docsLoader } from '@astrojs/starlight/loaders';
import { docsSchema } from '@astrojs/starlight/schema';
import { glob } from 'astro/loaders';
import { defineCollection, z } from 'astro:content';
import { decisionsLoader } from './lib/decisions-loader.mjs';

// A page declares the screenshots it teaches with in its sidecar,
// src/content/shots/<page path>.yaml (the recipes would bury the prose in its
// frontmatter; the page keeps its `::screenshot{#id}` directives). The sidecar is
// the single source: the generator (web/e2e/docs-shots.mjs) reads it to know what
// to capture, and the directive renders the image from the same entry, so the
// capture list and the embed can never drift apart. The PNGs themselves are a generated resource (see `make docs-shots`).
const screenshotStep = z.object({
  action: z.enum(['wait', 'click', 'hover', 'fill', 'press', 'hide', 'expect-count']),
  selector: z.string().optional(),
  value: z.string().optional(),
  // wait only: how long to hold for the selector, in ms (default two minutes).
  timeout: z.number().int().positive().optional(),
  // expect-count only: how many visible matches the selector must have (the capture
  // fails by name otherwise). hide takes every match out of both renders (web/e2e/shotsteps.mjs).
  count: z.number().int().nonnegative().optional(),
  // click only: keys held through the click (Alt, Shift, Control, Meta).
  modifiers: z.array(z.enum(['Alt', 'Shift', 'Control', 'Meta'])).optional(),
});

const screenshot = z.object({
  // Stable key: the PNG is public/screenshots/<id>.png and the directive is ::screenshot{#<id>}.
  id: z.string(),
  // Console route to capture, e.g. /web/secrets.
  path: z.string(),
  // Alt text; also the caption the embed renders.
  alt: z.string(),
  // false for the signed-out login screen; otherwise the dev bearer token is injected.
  auth: z.boolean().default(true),
  // Optional interactions before the shot (open a blade, hover a tooltip).
  steps: z.array(screenshotStep).default([]),
  // Regions to mask (cover with a solid box) in the gate's baseline render, for
  // non-deterministic regions like timestamps, so the image stays byte-stable and
  // the drift gate does not fire on data that legitimately changes every capture.
  // A Playwright selector is painted at the box of what it resolves to; a
  // `{ selector, width }` entry declares the box instead, painted at the value's
  // top-left and `width` CSS pixels wide, for a value whose width moves with the
  // clock (#1081); with `pin: true` the baseline also fixes the value at that width
  // while it is shot, so what follows it on its line holds still (#2827).
  // web/e2e/shotmasklib.mjs is the painter and validates entries.
  mask: z
    .array(
      z.union([
        z.string(),
        z.object({ selector: z.string(), width: z.number().int().positive() }).strict(),
        z.object({ selector: z.string(), width: z.number().int().positive(), pin: z.literal(true) }).strict(),
      ]),
    )
    .default([]),
});

// A page declares the walkthroughs it embeds the same way, in the same sidecar (#926). The script is
// web/e2e/walkthroughs/<id>.yaml and everything the embed shows (title,
// captions, poster, stills) comes from the recorder's manifest, copied into
// public/walkthroughs/<id>/ by `make docs-walkthroughs`, so the declaration is
// only the id: restating a caption here would drift from the recording.
const walkthrough = z.object({
  // The walkthrough's id: its script, its out dir, and ::walkthrough{#<id>}.
  id: z.string().regex(/^[a-z0-9][a-z0-9-]*$/),
});

const docs = defineCollection({
  loader: docsLoader(),
  schema: docsSchema(),
});

// The sidecars, validated by the schemas above at every build. No page renders
// from this collection: the directive plugins and the capture read the same files
// directly (src/plugins/shot-recipes.mjs, web/e2e/shotrecipes.mjs).
const shots = defineCollection({
  loader: glob({ pattern: '**/*.yaml', base: './src/content/shots' }),
  schema: z.object({
    screenshots: z.array(screenshot).optional(),
    walkthroughs: z.array(walkthrough).optional(),
  }),
});

// One entry per ADR file under src/content/decisions/ (#3118): each renders as its
// own page (src/pages/developer/architecture/decisions/[adr].astro), and the decision log's
// index table is generated from them (DecisionIndex.astro).
const decisions = defineCollection({
  loader: decisionsLoader(),
  schema: z.object({
    number: z.string(),
    value: z.number(),
    suffix: z.number(),
    file: z.string(),
    title: z.string(),
    plainTitle: z.string(),
    titleHtml: z.string(),
    date: z.string(),
    status: z.string(),
    statusHtml: z.string(),
    summary: z.string(),
    summaryHtml: z.string(),
    refs: z.array(z.number()),
  }),
});

export const collections = { docs, shots, decisions };
