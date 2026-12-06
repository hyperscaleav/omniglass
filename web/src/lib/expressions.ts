import { api } from "../api/client";
import type { PreviewEventRuleInputBody, PreviewEventRuleOutputBody, ValidateExpressionInputBody, ValidateExpressionOutputBody } from "../api/api.gen";

// The expression data layer (#958, #959, #960): thin typed wrappers over
// POST /expressions:validate (does a source compile at a site, and what may it
// name there) and POST /event-rules:preview (what would a candidate rule have
// done), plus the pure half the expression field renders a diagnostic with.

export type ValidateExpression = ValidateExpressionInputBody;
export type ExpressionCheck = ValidateExpressionOutputBody;
export type { ExpressionDiagnostic, ExpressionBinding } from "../api/api.gen";
export type PreviewEventRule = PreviewEventRuleInputBody;
// The answer every rule kind's preview gives is one row per owner (#3329);
// the event rule panel reads it flattened to its series, each naming its
// component.
type PreviewSeries = { component: string; component_id: string; instance?: string; since?: string };
type PreviewEdge = { component: string; component_id: string; instance?: string; at: string; kind: "fire" | "clear" };
export type RulePreview = Pick<PreviewEventRuleOutputBody, "owners_judged" | "owners_total" | "owner_cap" | "truncated"> & {
  in_force_now: PreviewSeries[];
  edges: PreviewEdge[];
  state_unknown: PreviewSeries[];
};

// flattenPreview reads the owner rows into the panel's series lists, in the
// server's order.
export function flattenPreview(r: PreviewEventRuleOutputBody): RulePreview {
  const out: RulePreview = { owners_judged: r.owners_judged, owners_total: r.owners_total, owner_cap: r.owner_cap, truncated: r.truncated, in_force_now: [], edges: [], state_unknown: [] };
  for (const o of r.owners ?? []) {
    const who = { component: o.owner, component_id: o.owner_id };
    for (const s of o.in_force ?? []) out.in_force_now.push({ ...who, instance: s.instance, since: s.since });
    for (const e of o.edges ?? []) out.edges.push({ ...who, instance: e.instance, at: e.at, kind: e.kind });
    for (const s of o.state_unknown ?? []) out.state_unknown.push({ ...who, instance: s.instance });
  }
  return out;
}

export async function validateExpression(body: ValidateExpression): Promise<ExpressionCheck> {
  const { data, error } = await api.POST("/expressions:validate", { body });
  if (error) throw error;
  return data as ExpressionCheck;
}

export async function previewEventRule(body: PreviewEventRule): Promise<RulePreview> {
  const { data, error } = await api.POST("/event-rules:preview", { body });
  if (error) throw error;
  return flattenPreview(data as PreviewEventRuleOutputBody);
}

// caretOf is the offending line of a source and a caret under a diagnostic's
// 1-based column, the way a compiler points; null when the diagnostic has no
// position or the line is not in the source.
export function caretOf(source: string, line: number, column: number): { text: string; caret: string } | null {
  if (line < 1 || column < 1) return null;
  const lines = source.split("\n");
  if (line > lines.length) return null;
  return { text: lines[line - 1], caret: `${" ".repeat(column - 1)}^` };
}
