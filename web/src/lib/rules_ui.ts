import { createContext } from "solid-js";

// The Event rules page owns the edit Drawer for both tiers (#3329): a blade's
// Edit closes the stack and opens it on the row's address (a system rule's
// prefixed system:, DRAWER_ADDRESS_PREFIX).
export type RulesUi = { openEdit: (rowId: string) => void };
export const RulesUiContext = createContext<RulesUi | null>(null);
