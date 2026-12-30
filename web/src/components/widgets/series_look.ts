// A series' look (#1831): the colours of lib/state_palette for values that only
// differ (no health meaning, told apart with any colour vision, on both themes), then the same
// hues dashed, then dotted. Never more colours, and never colour alone: every
// line is also named.
import { STATE_COLORS } from "../../lib/state_palette";

const DASHES = [undefined, "7 4", "2 3"];

export function seriesLook(slot: number): { color: string; dash?: string } {
  return { color: STATE_COLORS[slot % STATE_COLORS.length], dash: DASHES[Math.floor(slot / STATE_COLORS.length) % DASHES.length] };
}
