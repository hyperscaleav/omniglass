import type { Accessor } from "solid-js";
import type { JSX } from "@solidjs/web";
import SegmentedControl from "./ui/SegmentedControl";
import type { Chip } from "../lib/predicate";
import { tierOf, withTier, type TierChoice } from "../lib/tier_filter";

const OPTIONS = [
  { value: "all", label: "All" },
  { value: "component", label: "Component" },
  { value: "system", label: "System" },
];

// TierFilter is a rule list's All / Component / System control, the same
// segmented filter an entity's telemetry tab carries, over the list's tier:
// chip (lib/tier_filter), so choosing a segment and typing the chip agree.
export default function TierFilter(p: { chips: Accessor<Chip[]>; onChips: (chips: Chip[]) => void }): JSX.Element {
  return (
    <SegmentedControl
      data-testid="tier-filter"
      size="xs"
      label="Tier"
      options={OPTIONS}
      value={tierOf(p.chips())}
      onChange={(v) => p.onChips(withTier(p.chips(), v as TierChoice))}
    />
  );
}
