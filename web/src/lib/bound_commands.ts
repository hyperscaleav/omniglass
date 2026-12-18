import { createMemo } from "solid-js";
import { useRead } from "./read";
import { boundCommandTypes, derivedChoices, derivedCommandsQuery } from "./commands";
import { endpointsQuery } from "./endpoints";
import { driversQuery } from "./drivers";
import { can, useMe } from "./auth";

// createBoundCommands is the one answer to "can a command reach this component":
// the command types a driver attached to one of its endpoints binds, and the
// cycles it has through what feeds it (derived), for a caller who may issue. The panel's Issue button and an alarm row's Send command both
// ask it, so they can never disagree (#2466). `ready` is false until both reads
// have landed, so a caller does not read an empty list as "none can reach it".
const CATALOG_STALE_MS = 60_000;

export function createBoundCommands(componentId: () => string | undefined) {
  const me = useMe();
  const canIssue = () => can(me.data, "command", "issue");
  const on = () => canIssue() && !!componentId();
  // The catalog lists change rarely and are large, so a row that asks again
  // within a minute reuses its answer instead of downloading them (#3394).
  const endpoints = useRead(endpointsQuery, () => on() && ([] as const), { staleTime: CATALOG_STALE_MS });
  const drivers = useRead(driversQuery, () => on() && ([] as const), { staleTime: CATALOG_STALE_MS });
  // What feeds it can send a cycle its own driver does not bind (#3753). A
  // refusal (the caller may not command this component) leaves none.
  const derivedRead = useRead(derivedCommandsQuery, () => on() && ([componentId()!] as const), { retry: false });
  const bound = createMemo(() => {
    const id = componentId();
    return id ? boundCommandTypes(id, endpoints.data ?? [], drivers.data ?? []) : [];
  });
  const derived = createMemo(() => derivedChoices(derivedRead.data ?? [], bound()));
  const derivedSettled = () => !on() || !derivedRead.isPending || !!derivedRead.error;
  return { canIssue, bound, derived, ready: () => !!endpoints.data && !!drivers.data && derivedSettled(), endpoints: () => endpoints.data ?? [], drivers: () => drivers.data ?? [] };
}
