import { vitalValueText } from "./component_leaf";
import { tickLabels } from "./chart";

// The one way a value and its unit read on the console (#3089). A ratio is
// shown as a percent (a 0.04 ratio reads 4%): none at or above 10%, one
// decimal from 1%, and two significant figures under 1%, so a small loss is
// neither rounded to a healthy 0 nor inflated (0.0002 reads 0.02%, 0.0006
// reads 0.06%, never 0.1%).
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
  if (Math.abs(pct) >= 1 || pct === 0) return String(Math.round(pct * 10) / 10);
  return String(Number(pct.toPrecision(2)));
}

export function formatValue(value: unknown, unit?: string): FormattedValue {
  const u = unit?.trim();
  if (u === "ratio" && typeof value === "number" && Number.isFinite(value)) {
    return { text: percentText(value), unit: "%" };
  }
  return { text: vitalValueText(value), unit: u || undefined };
}

// unitGap is the space between a value and its unit: none before a percent.
export function unitGap(unit?: string): string {
  return unit === "%" ? "" : " ";
}

// valueWords is the value with its unit as one string: a percent joined
// without a space ("4%"), any other unit after one ("0.5 ms").
export function valueWords(value: unknown, unit?: string): string {
  const f = formatValue(value, unit);
  return f.unit ? `${f.text}${unitGap(f.unit)}${f.unit}` : f.text;
}

// ratioTickLabels labels a chart's y ticks (ratios) as percents.
export function ratioTickLabels(ticks: number[]): string[] {
  return tickLabels(ticks.map((t) => t * 100));
}
