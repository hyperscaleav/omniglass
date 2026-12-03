import { vitalValueText } from "./component_leaf";
import { tickLabels } from "./chart";

// The one way a value and its unit read on the console (#3089). A ratio is
// shown as a percent (a 0.04 ratio reads 4%): one decimal under 10%, none at
// or above, never a healthy 0 for a loss that is not 0 (0.0002 reads 0.02%).
// Every other unit keeps the vital formatting (at most two decimals) and its
// own unit.
export type FormattedValue = { text: string; unit?: string };

export function displayUnit(unit?: string): string | undefined {
  const u = unit?.trim();
  return u === "ratio" ? "%" : u || undefined;
}

function percentText(ratio: number): string {
  const pct = ratio * 100;
  if (Math.abs(pct) >= 10) return String(Math.round(pct));
  const one = Math.round(pct * 10) / 10;
  if (one === 0 && pct !== 0) return String(Number(pct.toPrecision(2)));
  return String(one);
}

export function formatValue(value: unknown, unit?: string): FormattedValue {
  const u = unit?.trim();
  if (u === "ratio" && typeof value === "number" && Number.isFinite(value)) {
    return { text: percentText(value), unit: "%" };
  }
  return { text: vitalValueText(value), unit: u || undefined };
}

// valueWords is the value with its unit as one string: a percent joined
// without a space ("4%"), any other unit after one ("0.5 ms").
export function valueWords(value: unknown, unit?: string): string {
  const f = formatValue(value, unit);
  return f.unit ? (f.unit === "%" ? `${f.text}%` : `${f.text} ${f.unit}`) : f.text;
}

// ratioTickLabels labels a chart's y ticks (ratios) as percents.
export function ratioTickLabels(ticks: number[]): string[] {
  return tickLabels(ticks.map((t) => t * 100));
}
