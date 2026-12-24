import { Show, createMemo } from "solid-js";
import Page from "../components/Page";
import { useRead } from "../lib/read";
import FlatList, { type FlatColumn } from "../components/FlatList";
import { identityColumn } from "../components/IdentityCell";
import { entityLabel } from "../lib/entities";
import { type Role, rolesQuery, roleFilterKeys } from "../lib/users";
import { identityRegistry } from "../lib/identityBlades";

// Roles: the catalog of roles on the shared FlatList surface (the same list shell
// and blade detail as Users and Groups), teaching the RBAC model against the real
// seeded roles. A row opens a read-only blade (the effective-permissions grid);
// custom-role editing is a later slice. Ordered by tier, least to most powerful,
// then anything custom.
const TIER = ["guest", "viewer", "operator", "deploy", "admin", "owner"];
const tierRank = (id: string) => {
  const i = TIER.indexOf(id);
  return i === -1 ? TIER.length : i;
};

const columns: FlatColumn<Role>[] = [
  identityColumn<Role>(),
  {
    key: "inherits", label: "Inherits", width: "200px", cell: (r) => (
      <Show when={r.inherits.length} fallback={<span class="text-faint">—</span>}>
        <span class="font-data text-xs text-muted">{r.inherits.join(", ")}</span>
      </Show>
    ),
  },
  // Counts held, the permissions the server enforces that this role covers, so
  // the number is the one the blade shows as Held. The effective strings are not
  // a count: one wildcard stands for many permissions.
  {
    key: "perms", label: "Permissions", width: "130px", sortVal: (r) => r.held?.length ?? 0,
    cell: (r) => <span class="tnum text-muted">{r.held?.length ?? 0}</span>,
  },
  // Origin rides its own column now that the name cell is the shared identity
  // treatment. It is the fact that separates a seeded role from one this fleet
  // wrote, which is what an operator is looking for once custom roles exist, so
  // it stays on the row rather than retiring with the old name cell.
  {
    key: "official", label: "Origin", width: "100px", sortVal: (r) => String(r.official),
    cell: (r) => <Show when={r.official}><span class="badge badge-soft badge-info badge-sm">official</span></Show>,
  },
];

export default function Roles() {
  const roles = useRead(rolesQuery);
  const ordered = createMemo(() => [...(roles.data ?? [])].sort((a, b) => tierRank(a.name) - tierRank(b.name) || a.name.localeCompare(b.name)));

  return (
    <Page route="/roles">
      <FlatList<Role>
        config={{
          entity: { name: "role", plural: "roles" },
          rows: ordered,
          loading: () => roles.isPending,
          error: () => roles.error,
          filterKeys: roleFilterKeys,
          filterPlaceholder: "filter roles by name or permission",
          columns,
          empty: "No roles yet.",
          // Roles cannot be made here (no New), but the bar keeps the height every
          // other list's create button gives it, so the tables line up (#2447).
          railExtra: () => <span class="h-8" aria-hidden="true" data-testid="bar-height" />,
          rowId: (r) => r.id,
          rowLabel: entityLabel,
          rowAlt: (r) => r.name,
          blades: { registry: identityRegistry, rootKind: "role" },
        }}
      />
    </Page>
  );
}
