// The system card's slot strip (#630 design fidelity): one square per slot
// the standard wants filled, computed over the ACTIVE slots' quorum from the
// health read. A filled square carries its occupant's state, an empty one is
// outlined. The gap line beneath uses the design's own words. Pure, and no
// health is computed: filled/down/empty are the server's assigned and down
// lists read back. An occupant the reader may not open is counted by the health
// read's per-slot hidden figure and drawn as a hidden square (#3033): never
// empty, never named.

import type { FleetHealth } from "./health";
import { activeSlots } from "./health";

export type SlotSquare = { kind: "filled" | "down" | "hidden" | "empty"; slot: string; occupant?: string };

export type SlotStrip = { squares: SlotSquare[]; filled: number; total: number; down: number; empty: number; hidden: number; note: string; hiddenNote: string };

export function slotStrip(health: FleetHealth): SlotStrip {
  const squares: SlotSquare[] = [];
  for (const r of activeSlots(health)) {
    const assigned = r.assigned_to ?? [];
    const downSet = new Set(r.down ?? []);
    const hidden = r.hidden ?? 0;
    // Occupants first (each a slot), then the hidden ones, then the remaining
    // quorum as empty.
    for (const name of assigned) squares.push({ kind: downSet.has(name) ? "down" : "filled", slot: r.name, occupant: name });
    for (let i = 0; i < hidden; i++) squares.push({ kind: "hidden", slot: r.name });
    for (let i = assigned.length + hidden; i < r.quorum; i++) squares.push({ kind: "empty", slot: r.name });
  }
  const filled = squares.filter((s) => s.kind === "filled").length;
  const down = squares.filter((s) => s.kind === "down").length;
  const empty = squares.filter((s) => s.kind === "empty").length;
  const hidden = squares.filter((s) => s.kind === "hidden").length;
  const total = squares.length;
  const note = empty > 0
    ? `${empty} required ${empty === 1 ? "slot" : "slots"} empty`
    : down > 0
      ? `${down} ${down === 1 ? "slot" : "slots"} down`
      : `${filled} of ${total} slots filled`;
  return { squares, filled, total, down, empty, hidden, note, hiddenNote: hidden > 0 ? `${hidden} not visible to you` : "" };
}
