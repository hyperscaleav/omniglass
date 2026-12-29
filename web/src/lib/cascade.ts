import { withBase } from "./base";
import { drawerHref } from "./drawer_address";

// A cascaded value (an outpost, a variable, a secret, a setting) shows only the
// value on the page. Where it was set is the tooltip. This is the one place the
// words for that are written, so every surface says them the same way.

export type CascadeKind = "pin" | "driver" | "component" | "system" | "location" | "platform" | "default";

export type ResolvedSource = {
  kind: CascadeKind;
  // The owner's page id, for the link.
  id?: string;
  // The owner's name and display label; the label wins when both are there.
  name?: string;
  label?: string;
  // True when the value is set on the thing being read ("Set at this location").
  here?: boolean;
};

export function sourceParts(s: ResolvedSource): { before: string; name?: string } {
  const owner = s.label ? s.label : s.name;
  switch (s.kind) {
    case "pin":
      return { before: "Pinned on this endpoint" };
    case "driver":
      return owner ? { before: "Set by the driver ", name: owner } : { before: "Set by the driver" };
    case "platform":
      return { before: "Set for the whole platform" };
    case "component":
      if (s.here) return { before: "Set on this component" };
      return owner ? { before: "Set on ", name: owner } : { before: "Set on a component you cannot open" };
    case "system":
      if (s.here) return { before: "Set on this system" };
      return owner ? { before: "Set on ", name: owner } : { before: "Set on a system you cannot open" };
    case "location":
      if (s.here) return { before: "Set at this location" };
      return owner ? { before: "Set at ", name: owner } : { before: "Set at a location you cannot open" };
    default:
      return { before: "The default" };
  }
}

export function sourceWords(s: ResolvedSource): string {
  const p = sourceParts(s);
  return p.before + (p.name ?? "");
}

// sourceHref is the owner's page, when there is one to open.
export function sourceHref(s: ResolvedSource): string | undefined {
  if (s.here || !s.id) return undefined;
  if (s.kind === "location") return withBase(`/locations/${s.id}`);
  if (s.kind === "component") return withBase(`/components/${s.id}`);
  if (s.kind === "system") return withBase(`/systems/${s.id}`);
  if (s.kind === "driver" && s.name) return withBase(drawerHref("driver", s.name));
  return undefined;
}
