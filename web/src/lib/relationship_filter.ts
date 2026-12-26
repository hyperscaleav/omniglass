import { createSignal } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { parseChips, type Chip } from "./predicate";
import { RELATIONSHIPS_TAB } from "./relationships";
import type { DetailHost } from "./tabstate";

// The filter chips over a Relationships tab (#4036). A page keeps them in its address,
// as Explore does, so a count on the Overview and a link from another page open the
// tab already narrowed; a blade keeps them to itself, as it does its tab.
export const CHIPS_PARAM = "chips";

export type RelationshipFilter = {
  chips: () => Chip[];
  setChips: (chips: Chip[]) => void;
  // Opens the Relationships tab on exactly these chips.
  open: (chips: Chip[]) => void;
};

const text = (chips: Chip[]) => (chips.length ? JSON.stringify(chips) : undefined);

export function createRelationshipFilter(host: DetailHost, selectTab: (key: string) => void): RelationshipFilter {
  if (host === "blade") {
    const [chips, setChips] = createSignal<Chip[]>([]);
    return {
      chips,
      setChips: (c) => { setChips(c); },
      open: (c) => {
        setChips(c);
        selectTab(RELATIONSHIPS_TAB);
      },
    };
  }
  const [search, setSearch] = useSearchParams();
  return {
    chips: () => parseChips(Array.isArray(search[CHIPS_PARAM]) ? search[CHIPS_PARAM][0] : search[CHIPS_PARAM]),
    setChips: (c) => setSearch({ [CHIPS_PARAM]: text(c) }, { replace: true }),
    open: (c) => setSearch({ tab: RELATIONSHIPS_TAB, [CHIPS_PARAM]: text(c) }),
  };
}
