import { describe, it, expect } from "vitest";
import { readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";

// Text meets WCAG AA in both themes (#972). Muted text used to be an opacity
// of the ink at each use site (an ink opacity step and its neighbours, 475
// of them), and most of those steps are under 4.5:1 on one theme or the other.
// The fix is at the token: two named tiers, `text-muted` and `text-faint`,
// whose per-theme alphas (app.css) are checked here against every surface the
// theme paints, so a theme edit that breaks the ratio fails here before a
// probe run has to find it on 91 pages.
const SRC = dirname(fileURLToPath(import.meta.url));
const css = readFileSync(join(SRC, "app.css"), "utf8");

const AA = 4.5;
// Headroom over AA for the translucent tints a muted line can sit on (a hovered
// row, a soft badge, a selected row), which draw it nearer the ink's own tone.
const TINT_HEADROOM = 0.3;

type Rgb = [number, number, number];
const rgb = (hex: string): Rgb => [1, 3, 5].map((i) => parseInt(hex.slice(i, i + 2), 16) / 255) as Rgb;
const lum = ([r, g, b]: Rgb) => {
  const f = (v: number) => (v <= 0.03928 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4);
  return 0.2126 * f(r) + 0.7152 * f(g) + 0.0722 * f(b);
};
const ratio = (a: Rgb, b: Rgb) => {
  const [x, y] = [lum(a), lum(b)];
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
};
const over = (ink: Rgb, ground: Rgb, alpha: number): Rgb => ink.map((v, i) => v * alpha + ground[i] * (1 - alpha)) as Rgb;

const themeBlock = (name: string) => css.match(new RegExp(`name:\\s*"${name}";([^}]*)\\}`))?.[1] ?? "";
const overrideBlock = (name: string) => css.match(new RegExp(`\\[data-theme="${name}"\\]\\s*\\{([^}]*)\\}`))?.[1] ?? "";
const token = (block: string, name: string) => block.match(new RegExp(`${name}:\\s*(#[0-9a-fA-F]{6})`))?.[1];
const alpha = (block: string, name: string) => {
  const m = block.match(new RegExp(`${name}:\\s*(\\d+)%`));
  return m ? Number(m[1]) / 100 : undefined;
};

describe("muted text tiers", () => {
  for (const theme of ["omniglass-dark", "omniglass-light"]) {
    for (const tier of ["muted", "faint"]) {
      it(`${tier} text clears AA on every ${theme} surface`, () => {
        const t = themeBlock(theme);
        const a = alpha(overrideBlock(theme), `--og-text-${tier}-alpha`);
        expect(a, `--og-text-${tier}-alpha is defined for ${theme}`).toBeDefined();
        const ink = rgb(token(t, "--color-base-content") as string);
        for (const surface of ["base-100", "base-200", "base-300"]) {
          const ground = rgb(token(t, `--color-${surface}`) as string);
          const r = ratio(over(ink, ground, a as number), ground);
          expect(r, `${tier} on ${surface}: ${r.toFixed(2)}:1`).toBeGreaterThanOrEqual(AA + TINT_HEADROOM);
        }
      });
    }
  }
});

// A selected menu row paints the theme's neutral ground with its neutral-content ink
// (daisyUI's --menu-active-bg / -fg), not the page ground. A muted or faint line in it
// (the sidebar's count pill, #3027) is the page ink at an alpha, which on the light
// theme is dark on dark. Inside the selected row those tiers read as the row's own ink
// at a per-theme alpha, held here against the neutral ground.
describe("muted text in a selected menu row (#3027)", () => {
  it("restates both tiers over the row's own ink", () => {
    expect(css).toMatch(/\.menu-active\s+\.text-muted[^{]*\{[^}]*--color-neutral-content[^}]*--og-selected-muted-alpha/);
    expect(css).toMatch(/\.menu-active\s+\.text-faint[^{]*\{[^}]*--color-neutral-content[^}]*--og-selected-faint-alpha/);
  });
  for (const theme of ["omniglass-dark", "omniglass-light"]) {
    for (const tier of ["muted", "faint"]) {
      it(`${tier} text clears AA on the ${theme} selected row`, () => {
        const t = themeBlock(theme);
        const a = alpha(overrideBlock(theme), `--og-selected-${tier}-alpha`);
        expect(a, `--og-selected-${tier}-alpha is defined for ${theme}`).toBeDefined();
        const ink = rgb(token(t, "--color-neutral-content") as string);
        const ground = rgb(token(t, "--color-neutral") as string);
        const r = ratio(over(ink, ground, a as number), ground);
        expect(r, `${tier} on the selected row: ${r.toFixed(2)}:1`).toBeGreaterThanOrEqual(AA + TINT_HEADROOM);
      });
    }
  }
  it("the unfixed state is what the ticket says: faint page ink on the light neutral is under AA", () => {
    const t = themeBlock("omniglass-light");
    const ink = rgb(token(t, "--color-base-content") as string);
    const ground = rgb(token(t, "--color-neutral") as string);
    const a = alpha(overrideBlock("omniglass-light"), "--og-text-faint-alpha") as number;
    expect(ratio(over(ink, ground, a), ground)).toBeLessThan(AA);
  });
});

function walk(dir: string): string[] {
  const out: string[] = [];
  for (const entry of readdirSync(dir, { withFileTypes: true })) {
    const full = join(dir, entry.name);
    if (entry.isDirectory()) out.push(...walk(full));
    else if (/\.(tsx?|css)$/.test(entry.name) && !/\.test\.tsx?$/.test(entry.name)) out.push(full);
  }
  return out;
}

// An ink at 60% or less is under AA on the light ground (60% is 4.56:1 on the
// base-300 tint, and falls under it on any tint), so no site may spell one: a
// muted line wears a tier.
describe("no opacity-stepped muted text", () => {
  it("text-base-content/<=60 does not appear in the console", () => {
    const bad: string[] = [];
    for (const file of walk(SRC)) {
      const text = readFileSync(file, "utf8");
      for (const m of text.matchAll(/text-base-content\/(\d+)/g)) {
        if (Number(m[1]) <= 60) bad.push(`${file.slice(SRC.length + 1)}: ${m[0]}`);
      }
    }
    expect(bad.slice(0, 20), `${bad.length} sites; use text-muted or text-faint`).toEqual([]);
  });
});

// Every tinted badge is one recipe (#3718): its hue at one fill and one border, its
// text in an ink that reads on that fill. Two recipes used to be mixed, so a grey or
// orange badge had a clear box beside a red or yellow one whose box nearly vanished,
// and the two did not look lined up. The strengths are read from app.css, so a badge
// that steps out of the recipe fails here.
const BADGES = [
  "badge-soft.badge-error", "badge-soft.badge-warning", "badge-soft.badge-success", "badge-soft.badge-info", "badge-soft.badge-primary", "badge-soft.badge-secondary",
  "badge-ghost", "badge-healthy", "badge-average", "badge-disaster", "badge-up", "badge-unknown", "badge-snoozed", "badge-incomplete",
];

describe("badges are one recipe (#3718)", () => {
  const bare = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const rules = [...bare.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map((m) => ({ sels: m[1].split(",").map((x) => x.trim()), body: m[2] }));
  const varOf = (sel: string, name: string) => rules.filter((r) => r.sels.includes(`.${sel}`)).map((r) => r.body.match(new RegExp(`${name}:\\s*([^;]+)`))?.[1]).filter(Boolean).at(-1)?.trim();
  const shared = rules.find((r) => /var\(--badge-fill/.test(r.body));
  const fallback = (name: string) => Number(shared?.body.match(new RegExp(`var\\(${name},\\s*(\\d+)%\\)`))?.[1]) / 100;

  it("takes every badge's fill and border from one rule", () => {
    for (const b of BADGES) expect(shared?.sels, b).toContain(b.startsWith("badge-soft") ? ".badge-soft" : `.${b}`);
    const own = rules.filter((r) => r !== shared && /(^|;)\s*(background|background-color|border-color)\s*:/.test(r.body) && r.sels.some((x) => /\.(badge-|tag-pill)/.test(x)));
    expect(own.map((r) => r.sels.join(", "))).toEqual([]);
  });

  for (const theme of ["omniglass-dark", "omniglass-light"]) {
    const block = `${themeBlock(theme)};${overrideBlock(theme)}`;
    // resolve follows var(--token, fallback) to the theme's value.
    const resolve = (v: string | undefined): string | undefined => {
      if (!v || !v.startsWith("var(")) return v;
      const m = v.match(/^var\((--[a-z0-9-]+)(?:,\s*(.+))?\)$/);
      if (!m) return undefined;
      const hit = block.match(new RegExp(`${m[1]}:\\s*([^;]+)`))?.[1]?.trim();
      return resolve(hit ?? m[2]);
    };
    const grounds = ["base-100", "base-200", "base-300"].map((x) => rgb(token(block, `--color-${x}`) as string));
    const look = (b: string) => {
      const hue = resolve(varOf(b, "--badge-hue"));
      expect(hue, `${b} names its hue`).toMatch(/^#/);
      const pct = (name: string) => {
        const v = resolve(varOf(b, name));
        return v ? Number(v.replace("%", "")) / 100 : fallback(name);
      };
      return { hue: rgb(hue!), ink: rgb(resolve(varOf(b, "--badge-ink")) ?? hue!), fill: pct("--badge-fill"), line: pct("--badge-line") };
    };
    for (const b of BADGES) {
      it(`${b} text clears AA on ${theme}`, () => {
        const l = look(b);
        for (const g of grounds) {
          const ground = over(l.hue, g, l.fill);
          expect(ratio(l.ink, ground), `${b}: ${ratio(l.ink, ground).toFixed(2)}:1`).toBeGreaterThanOrEqual(AA);
        }
      });
    }
    it(`every badge's box shows about as clearly as the next on ${theme}`, () => {
      const lines = BADGES.map((b) => ({ b, r: Math.min(...grounds.map((g) => ratio(over(look(b).hue, g, look(b).line), g))) }));
      const said = lines.map((x) => `${x.b} ${x.r.toFixed(2)}`).join(", ");
      const all = lines.map((x) => x.r);
      expect(Math.min(...all), said).toBeGreaterThanOrEqual(1.3);
      expect(Math.max(...all) / Math.min(...all), said).toBeLessThanOrEqual(1.6);
    });
  }
});
