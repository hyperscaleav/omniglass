import { api } from "../api/client";
import type { PowerOutputBody } from "../api/api.gen";
import { liveRead } from "./live";

// What feeds a component (#3753): the PDU outlet or switch port its power
// connection names, and whether it can be power cycled there. The server
// decides both; the card draws them.

export type ComponentPower = PowerOutputBody;
export type PowerSupply = NonNullable<ComponentPower["supplies"]>[number];

export async function componentPower(name: string): Promise<ComponentPower> {
  const { data, error } = await api.GET("/components/{name}/power", { params: { path: { name } } });
  if (error) throw error;
  return data as ComponentPower;
}

// Follows the component's own topic, which the server also wakes when the PDU
// or switch that feeds it is read (#3753).
export const componentPowerLive = liveRead("component-power/live", componentPower, (name) => [`component:${name}`], undefined, { observed: true });

// The words for each way of cycling.
export const CYCLE_LABEL: Record<PowerSupply["command_type"], string> = {
  "power-cycle": "Power cycle",
  "poe-cycle": "PoE cycle",
};
