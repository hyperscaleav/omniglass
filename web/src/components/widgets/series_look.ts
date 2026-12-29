// A series' look (#1831): the validated hues of lib/state_palette (no health
// meaning, told apart with any colour vision, on both themes), then the same
// hues dashed, then dotted. Never more colours, and never colour alone: every
// line is also named.
import { STATE_HEX } from "../../lib/state_palette";

const DASHES = [undefined, "7 4", "2 3"];

export function seriesLook(slot: number): { color: string; dash?: string } {
  return { color: STATE_HEX[slot % STATE_HEX.length], dash: DASHES[Math.floor(slot / STATE_HEX.length) % DASHES.length] };
}
