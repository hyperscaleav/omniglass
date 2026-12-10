import { createMemo } from "solid-js";
import { useRead } from "./read";
import { boundCommandTypes } from "./commands";
import { endpointsQuery } from "./endpoints";
import { driversQuery } from "./drivers";
import { can, useMe } from "./auth";

// createBoundCommands is the one answer to "can a command reach this component":
// the command types a driver attached to one of its endpoints binds, for a caller
// who may issue. The panel's Issue button and an alarm row's Send command both
// ask it, so they can never disagree (#2466). `ready` is false until both reads
// have landed, so a caller does not read an empty list as "none can reach it".
export function createBoundCommands(componentId: () => string | undefined) {
  const me = useMe();
  const canIssue = () => can(me.data, "command", "issue");
  const on = () => canIssue() && !!componentId();
  const endpoints = useRead(endpointsQuery, () => on() && ([] as const));
  const drivers = useRead(driversQuery, () => on() && ([] as const));
  const bound = createMemo(() => {
    const id = componentId();
    return id ? boundCommandTypes(id, endpoints.data ?? [], drivers.data ?? []) : [];
  });
  return { canIssue, bound, ready: () => !!endpoints.data && !!drivers.data, endpoints: () => endpoints.data ?? [], drivers: () => drivers.data ?? [] };
}
