import type { Chip } from "./predicate";

// The tier a rule list shows (#3329): a rule catalog serves both tiers (one
// model), and its All / Component / System control is the tier: chip, so the
// control and a typed chip are one filter. Pure: the chips in, the chips out.
export type TierChoice = "all" | "component" | "system";

export const TIER_KEY = "tier";

// tierOf reads the choice out of the chips: one tier chip naming one tier is
// that tier; no tier chip, or one the control cannot say, is All.
export function tierOf(chips: Chip[]): TierChoice {
  const t = chips.filter((c) => c.key === TIER_KEY);
  if (t.length !== 1 || t[0].op !== "eq" || t[0].values.length !== 1) return "all";
  const v = t[0].values[0];
  return v === "component" || v === "system" ? v : "all";
}

// withTier sets the choice: any tier chip goes, and a tier other than All
// is one chip in its place.
export function withTier(chips: Chip[], tier: TierChoice): Chip[] {
  const rest = chips.filter((c) => c.key !== TIER_KEY);
  return tier === "all" ? rest : [...rest, { key: TIER_KEY, op: "eq", values: [tier] }];
}
