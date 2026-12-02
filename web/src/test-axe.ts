import axe from "axe-core";

// The probe's own accessibility check (web/e2e/probe.spec.ts: axe-core, WCAG 2
// A and AA) run on a rendered subtree in a unit test, so a component's
// violations fail `make test-short` and not only a lab probe. Rules that need
// real layout or paint (color-contrast, scrollable-region-focusable) cannot
// answer in jsdom and are the probe's; a test that pins one of those names it
// in `rules`.
export type AxeViolation = { id: string; impact: string | null | undefined; nodes: { target: string; html: string }[] };

export async function axeViolations(root: Element, rules?: string[]): Promise<AxeViolation[]> {
  const r = await axe.run(root, {
    ...(rules ? { runOnly: { type: "rule" as const, values: rules } } : { runOnly: { type: "tag" as const, values: ["wcag2a", "wcag2aa"] } }),
    rules: { "color-contrast": { enabled: false }, "scrollable-region-focusable": { enabled: !!rules?.includes("scrollable-region-focusable") } },
  });
  return r.violations.map((v) => ({ id: v.id, impact: v.impact, nodes: v.nodes.map((n) => ({ target: n.target.join(" "), html: n.html })) }));
}
