import { entityLabel } from "../lib/entities";
import { hasChanges, changedFields, createUnsure, fieldMarks, rebase, type FieldMark } from "../lib/changes";
import { createEffect, createMemo, createSignal, Show } from "solid-js";
import { query, useSearchParams } from "@solidjs/router";
import { revalidated, useRead } from "../lib/read";
import GrantBuilder, { type SaveOrder, type SentGrant } from "../components/GrantBuilder";
import { RelatedList } from "../components/DetailShell";
import KVStacked from "../components/KVStacked";
import { useBlades, useBladeEdit } from "../lib/blades";
import type { BladeDef } from "../lib/blades";
import { resettle, type Mark, mergeStaged, nothingStaged, stageAdd, stageRemove, unstage } from "../lib/staged";
import type { ExistingGrant, GrantRef, ScopeOp } from "../lib/grantdraft";
import {
  type GroupMapping, type GroupMember,
  GROUPS_KEY, groupQuery, groupMembersQuery, groupMappingsQuery, groupGrantsQuery, groupName, memberName, memberSource, issuerHost,
  createGroupMapping, deleteGroupMapping,
  updateGroup, deleteGroup,
  addGroupMember, removeGroupMember,
  createGroupGrant, revokeGroupGrant,
  getGroup, listGroupMembers, listGroupMappings, listGroupGrants,
} from "../lib/groups";
import { useEditParam } from "../lib/editurl";
import { useGrantScopes } from "../lib/grant_scope";
import { firstParam } from "../lib/drawer_address";
import { type ScopeKind, usersQuery, rolesQuery, userName, kindLabel } from "../lib/users";
import { useMe, can } from "../lib/auth";
import { useAuthStatus } from "../lib/authStatus";
import { describeError } from "../lib/format";
import LoadFailed from "../components/LoadFailed";
import { confirmDelete } from "../lib/confirm";
import type { Step } from "../lib/leave_guard";

// What can be staged on a group. A stored member is named by the user it is, so
// that user's id is the row's id. A mapping is named by its claim value and its
// provider; a new one takes the configured provider, so it names none.
type NewMember = { id: string };
type MemberRow = GroupMember & { id: string };
type NewMapping = { claim_value: string; issuer?: string };
const sameMember = (a: NewMember, b: NewMember) => a.id === b.id;
const sameMapping = (a: NewMapping, b: NewMapping) => a.claim_value === b.claim_value && (!a.issuer || !b.issuer || a.issuer === b.issuer);

// GroupDetail is a group's blade body under the read -> Edit -> Save contract. Read
// mode shows the profile, members (a drill to the member's user blade when the
// Groups page is the root), and inherited grants, all read-only. Edit mode (the
// header pencil) turns label / description into inputs, stages member add /
// remove, activates the grant builder, and reveals a red Delete in the footer;
// Save commits the whole session, Cancel reverts. The group's own edits stay
// staged locally until Save so the operator can check their work first.
export function GroupDetail(props: { id: string }) {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const canManage = () => can(me.data, "user_group", "update");
  const canDelete = () => can(me.data, "user_group", "delete");
  const canGrant = () => can(me.data, "user_grant", "create");
  const canRevoke = () => can(me.data, "user_grant", "delete");

  const group = useRead(groupQuery, () => [props.id]);
  const members = useRead(groupMembersQuery, () => [props.id]);
  const users = useRead(usersQuery, () => canManage() && ([] as const));
  const mappings = useRead(groupMappingsQuery, () => [props.id]);

  // A new mapping takes the configured provider, so with none the server
  // refuses it (#4477). A status not read says nothing, and the add stays.
  const authStatus = useAuthStatus();
  const noSSO = () => authStatus.data?.sso_providers?.length === 0;

  const editing = () => edit.editing();
  const canDrillMembers = () => blades.stack()[0]?.kind === "group";

  // Staged member and provider-group changes (applied on Save), held apart from
  // the stored lists so that reading those again cannot clear them (lib/staged).
  // The lists below always show what the save would leave.
  const [stagedMembers, setStagedMembers] = createSignal(nothingStaged<NewMember, MemberRow>());
  const [stagedMappings, setStagedMappings] = createSignal(nothingStaged<NewMapping, GroupMapping>());
  const memberMerge = createMemo(() => mergeStaged((members.data ?? []).map((m) => ({ ...m, id: m.user_id })), stagedMembers(), sameMember));
  const mappingMerge = createMemo(() => mergeStaged(mappings.data ?? [], stagedMappings(), sameMapping));
  const [label, setLabel] = createSignal("");
  const [description, setDescription] = createSignal("");
  const [err, setErr] = createSignal<string | null>(null);
  let grantCommit: (step?: Step, order?: SaveOrder) => Promise<void> = async (_step, order) => order?.({ added: false, removed: false }, async () => {}, async () => {});
  let grantCancel: () => void = () => {};
  let grantDirty: () => boolean = () => false;

  // Seed the profile inputs from the group when edit mode opens (untracked on the
  // group data, so a background refetch does not clobber in-progress edits).
  // The fields as the form opened, which a save compares with (#4182).
  let opened = { label: "", description: "" };
  // A field, or a staged change, whose write got no answer (#4184).
  type Unknown =
    | FieldMark
    | ({ list: "member" } & Mark<NewMember, MemberRow>)
    | ({ list: "mapping" } & Mark<NewMapping, GroupMapping>);
  const unsure = createUnsure<Unknown>();
  createEffect(() => edit.editing(), (isEditing) => {
    if (isEditing) {
      // Sign-on may have been set up since the console read it.
      authStatus.refetch();
      unsure.clear();
      opened = { label: group.data?.label ?? "", description: group.data?.description ?? "" };
      setLabel(opened.label);
      setDescription(opened.description);
    }
  });

  const userById = (id: string) => (users.data ?? []).find((p) => p.id === id);
  const memberItems = createMemo(() => [
    ...memberMerge().kept.map((m) => ({ id: m.id, kind: "user", name: memberName(m), badge: kindLabel(m.kind), sub: memberSource(m) })),
    ...memberMerge().adds.map(({ id }) => {
      const p = userById(id);
      return { id, kind: "user", name: p ? userName(p) : id, badge: p ? kindLabel(p.kind) : "" };
    }),
  ]);
  const shownIds = createMemo(() => new Set(memberItems().map((i) => i.id)));
  const addable = createMemo(() => (users.data ?? []).filter((p) => !shownIds().has(p.id)));

  // A change whose write got no answer remembers what was last asked of it.
  const clickMember = (id: string, wants: boolean) =>
    unsure.amend((m) => ("list" in m && m.list === "member" && m.item.id === id ? { ...m, wants } : m));
  const clickMapping = (claim_value: string, wants: boolean) =>
    unsure.amend((m) => ("list" in m && m.list === "mapping" && m.item.claim_value === claim_value ? { ...m, wants } : m));
  const removeMember = (id: string) => {
    clickMember(id, false);
    const stored = memberMerge().kept.find((m) => m.id === id);
    setStagedMembers((s) => (stored ? stageRemove(s, stored, sameMember) : unstage(s, { id }, sameMember)));
  };
  const addMember = (id: string) => {
    if (!id) return;
    clickMember(id, true);
    setStagedMembers((s) => stageAdd(s, { id }, sameMember));
  };
  const mappingItems = createMemo(() => [
    ...mappingMerge().kept.map((m) => ({ id: m.id, kind: "idp-mapping", name: m.claim_value, sub: issuerHost(m.issuer) })),
    ...mappingMerge().adds.map((m) => ({ id: `new:${m.claim_value}`, kind: "idp-mapping", name: m.claim_value, sub: "on save" })),
  ]);
  const removeMapping = (item: { id: string; name: string }) => {
    clickMapping(item.name, false);
    const stored = mappingMerge().kept.find((m) => m.id === item.id);
    setStagedMappings((s) => (stored ? stageRemove(s, stored, sameMapping) : unstage(s, { claim_value: item.name }, sameMapping)));
  };
  const addMapping = (claim_value: string) => {
    if (!claim_value) return;
    clickMapping(claim_value, true);
    if (!mappingMerge().kept.some((m) => m.claim_value === claim_value)) setStagedMappings((s) => stageAdd(s, { claim_value }, sameMapping));
  };

  const resetStaging = () => {
    setStagedMembers(nothingStaged<NewMember, MemberRow>());
    setStagedMappings(nothingStaged<NewMapping, GroupMapping>());
    setErr(null);
  };
  // What is staged belongs to one group.
  const groupID = createMemo(() => props.id);
  createEffect(groupID, () => { resetStaging(); }, { defer: true });

  edit.bind({
    editable: canManage,
    // Staged members and grants are picked, not typed, and still the person's (#4181).
    dirty: () => {
      const [people, maps] = [memberMerge(), mappingMerge()];
      return [people.adds, people.removes, maps.adds, maps.removes].some((l) => l.length > 0) || grantDirty();
    },
    destructive: () => (canDelete() ? { label: "Delete user group", tone: "danger", onClick: removeGroup } : undefined),
    save: async (step) => {
      setErr(null);
      // An emptied field is sent empty, which clears it (#4183).
      const wire = (f: typeof opened) => ({ label: f.label.trim(), description: f.description.trim() });
      // What the server has taken is unstaged, so the next Save sends the rest.
      const done: (() => void)[] = [];
      try {
        // What got no answer is read again first; a read that fails stops here.
        const got = !unsure.any() ? undefined : await unsure.settle(async () => ({
          group: await getGroup(props.id), members: await listGroupMembers(props.id), mappings: await listGroupMappings(props.id),
        }));
        let [people, maps] = [memberMerge(), mappingMerge()];
        if (got) {
          rebase(opened, wire({ label: label(), description: description() }), got.marks.filter((m) => "field" in m), wire({ label: got.now.group.label ?? "", description: got.now.group.description ?? "" }));
          const rows = got.now.members.map((m) => ({ ...m, id: m.user_id }));
          const marks = got.marks.filter((m) => "list" in m);
          const m = resettle(stagedMembers(), marks.filter((x) => x.list === "member"), rows, sameMember, (row) => ({ id: row.id }));
          const p = resettle(stagedMappings(), marks.filter((x) => x.list === "mapping"), got.now.mappings, sameMapping, (row) => ({ claim_value: row.claim_value, issuer: row.issuer }));
          setStagedMembers(m);
          setStagedMappings(p);
          [people, maps] = [mergeStaged(rows, m, sameMember), mergeStaged(got.now.mappings, p, sameMapping)];
        }
        const changed = changedFields(wire(opened), wire({ label: label(), description: description() }));
        if (hasChanges(changed)) await step(unsure.sent(fieldMarks(opened, changed), updateGroup(props.id, changed)), Object.keys(changed).map((k) => `the ${k}`));
        // What landed is what a retry compares with, should a later step fail.
        Object.assign(opened, changed);
        // A removal is named apart from its list: the additions may never go.
        const member = async (write: Promise<unknown>, m: NewMember, part = "the members") => {
          await step(write, part);
          done.push(() => setStagedMembers((s) => unstage(s, m, sameMember)));
        };
        const mapping = async (write: Promise<unknown>, m: NewMapping, part = "the provider groups") => {
          await step(write, part);
          done.push(() => setStagedMappings((s) => unstage(s, m, sameMapping)));
        };
        const removeMembers = async (rows: MemberRow[]) => {
          for (const m of rows) await member(unsure.sent({ list: "member", op: "remove", item: m }, removeGroupMember(props.id, m.id)), m, "the member removals");
        };
        const removeMappings = async () => {
          for (const m of maps.removes) await mapping(unsure.sent({ list: "mapping", op: "remove", item: m }, deleteGroupMapping(props.id, m.id)), m, "the provider group removals");
        };
        const addPeople = async () => {
          for (const m of people.adds) await member(unsure.sent({ list: "member", op: "add", item: m }, addGroupMember(props.id, m.id)), m);
          for (const m of maps.adds) await mapping(unsure.sent({ list: "mapping", op: "add", item: m }, createGroupMapping(props.id, m.claim_value)), m);
        };
        // What cannot touch the saver's own access goes first: a save that
        // stops halfway has given nobody anything extra. In a group they are
        // in, what can touch it waits for the additions, or they would lose the
        // right to send them (#4385).
        const self = me.data?.user.id;
        const myRow = [...people.kept, ...people.removes].find((m) => m.id === self);
        // A membership single sign-on brought goes with its provider's last
        // mapping here. A new mapping is the configured provider's, taken to be
        // theirs.
        const issuer = myRow && "source" in myRow && myRow.source === "idp" ? myRow.issuer : undefined;
        const leavesNone = maps.adds.length === 0 && !maps.kept.some((m) => m.issuer === issuer);
        await grantCommit(step, async (owner, removeGrants, addGrants) => {
          // An owner grant and a provider group may not meet on the way, so
          // that pair swaps removal first, whoever saves it.
          const swap = (owner.removed && maps.adds.length > 0) || (owner.added && maps.removes.length > 0);
          await removeMembers(people.removes.filter((m) => m.id !== self));
          // In their own group, every other new grant goes in before anything
          // of theirs goes.
          if (swap && myRow) await addGrants(false);
          // For a saver single sign-on brought in, a mapping removal waits for
          // the new mapping; one that would take them out waits for the grants.
          const mappingsAt = !myRow || swap || issuer === undefined ? "first" : leavesNone ? "last" : "added";
          if (mappingsAt === "first") await removeMappings();
          // The owner grant goes early only to make room for a provider group.
          const ownerEarly = !!myRow && owner.removed && maps.adds.length > 0;
          if (!myRow) await removeGrants();
          else if (ownerEarly) await removeGrants(true);
          await addPeople();
          await addGrants(swap && myRow ? true : undefined);
          if (mappingsAt === "added") await removeMappings();
          if (myRow) await removeGrants(ownerEarly ? false : undefined);
          if (mappingsAt === "last") await removeMappings();
          // Leaving the group takes their rights with it: last of all. Never
          // part of a swap, so this holds there too.
          // A mapping removal that took an SSO member out has already done it.
          const gone = leavesNone && maps.removes.some((m) => m.issuer === issuer);
          for (const m of people.removes.filter((m) => m.id === self)) {
            if (gone) done.push(() => setStagedMembers((s) => unstage(s, m, sameMember)));
            else await removeMembers([m]);
          }
        });
      } catch (e) {
        // Show what is stored now. The slot says why beside Save (SaveError).
        await revalidated(GROUPS_KEY);
        done.forEach((forget) => forget());
        throw e; // keep edit mode open so the operator can retry
      }
      await revalidated(GROUPS_KEY);
      resetStaging();
    },
    cancel: () => {
      resetStaging();
      grantCancel();
    },
  });

  // The blade's edit mode composes with its id deep link (#762): ?open=<id>&edit=1
  // opens this blade already editing once its data has loaded (and the caller can
  // manage it), which is also how the create flow hands off. Gated on the URL
  // naming THIS blade, so a stale ?edit=1 beside another group's id (or none)
  // cannot flip a blade the operator merely clicked open.
  const [searchParams] = useSearchParams();
  const linked = () => (firstParam(searchParams.open) ?? firstParam(searchParams.g)) === props.id;
  useEditParam(edit, { ready: () => !!group.data && linked(), canUpdate: canManage });

  async function removeGroup() {
    if (!(await confirmDelete({ kind: "user group", name: group.data ? groupName(group.data) : "", consequence: "Members keep their direct grants; they stop inheriting this group's." }))) return;
    try {
      await deleteGroup(props.id);
      // The group is gone, so close the blade first (unmounting its detail, members,
      // and grants queries) and drop the dead detail caches, then refresh the list.
      // Refreshing before closing would refetch the deleted id and 404.
      blades.close();
      for (const k of [groupQuery.keyFor(props.id), groupMembersQuery.keyFor(props.id), groupMappingsQuery.keyFor(props.id), groupGrantsQuery.keyFor(props.id)]) query.delete(k);
      await revalidated(GROUPS_KEY);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  return (
    <div class="flex flex-col gap-5">
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
      </Show>

      <div class="grid grid-cols-2 gap-3">
        <KVStacked bind="name" value={<span class="font-data">{group.data?.name}</span>} />
        {/* No count of members not read; the list below says where they are. */}
        <Show when={members.data}>
          <KVStacked label="Members" value={<span class="tnum text-sm">{memberItems().length}</span>} />
        </Show>
      </div>

      <Show
        when={editing()}
        fallback={
          <Show when={group.data?.description}>
            <KVStacked label="Description" value={<span class="text-sm">{group.data!.description}</span>} />
          </Show>
        }
      >
        <div class="flex flex-col gap-3">
          <label class="flex flex-col gap-1">
            <span class="eyebrow">Label</span>
            <input class="input input-bordered w-full" value={label()} placeholder="Field Crew" onInput={(e) => setLabel(e.currentTarget.value)} />
          </label>
          <label class="flex flex-col gap-1">
            <span class="eyebrow">Description</span>
            <input class="input input-bordered w-full" value={description()} onInput={(e) => setDescription(e.currentTarget.value)} />
          </label>
        </div>
      </Show>

      <RelatedList
        label="Members"
        items={memberItems()}
        empty="No members yet."
        failed={members.data ? undefined : members.error}
        retrying={members.isFetching}
        onRetry={() => members.refetch()}
        loading={members.isPending}
        onOpen={!editing() && canDrillMembers() ? (item) => blades.push({ kind: "user", id: item.id }) : undefined}
        onRemove={editing() ? (item) => removeMember(item.id) : undefined}
        add={editing() ? { placeholder: "Add a member...", options: addable().map((p) => ({ id: p.id, label: userName(p) })), onAdd: addMember, canAdd: true } : undefined}
      />

      <div class="flex flex-col gap-1.5" data-testid="idp-groups">
        <RelatedList
          label="Identity provider groups"
          items={mappingItems()}
          empty="No identity provider group maps here."
          failed={mappings.data ? undefined : mappings.error}
          retrying={mappings.isFetching}
          onRetry={() => mappings.refetch()}
          loading={mappings.isPending}
          onRemove={editing() ? (item) => removeMapping(item) : undefined}
          add={editing() ? { placeholder: "A groups claim value, e.g. av-support", onAdd: addMapping, canAdd: !noSSO() } : undefined}
          hint={editing() && noSSO() ? "Single sign-on is not set up, so no provider group can be added." : undefined}
        />
        <p class="text-xs text-faint">
          A person who signs in with single sign-on joins this group when their provider's groups claim carries one of these
          values, and leaves it at the sign-in or re-check whose token no longer does; those members show as from SSO. A member
          added here stays. No provider group may reach an owner, so a group with an owner grant cannot be mapped.
        </p>
      </div>

      <div>
        <div class="eyebrow mb-1.5">Grants (inherited by every member)</div>
        <GroupGrantEditor
          id={props.id}
          editing={editing()}
          canGrant={canGrant()}
          canRevoke={canRevoke()}
          onBind={(h) => { grantCommit = h.commit; grantCancel = h.cancel; grantDirty = h.dirty; }}
        />
      </div>
    </div>
  );
}

// GroupGrantEditor wires the shared GrantBuilder to a group's grants. In read mode
// the builder shows chips only (canGrant / canRevoke gated on `editing`); in edit
// mode it goes live and binds its commit up, so the blade's Save applies the grant
// diff as part of one edit session.
function GroupGrantEditor(props: { id: string; editing: boolean; canGrant: boolean; canRevoke: boolean; onBind: (h: { commit: (step?: Step, order?: SaveOrder) => Promise<void>; cancel: () => void; dirty: () => boolean }) => void }) {
  const needTrees = () => props.canGrant || props.canRevoke;
  const grants = useRead(groupGrantsQuery, () => [props.id]);
  const roles = useRead(rolesQuery, () => props.canGrant && ([] as const));
  const scopes = useGrantScopes(needTrees);

  const asGrants = (list: Awaited<ReturnType<typeof listGroupGrants>>): ExistingGrant[] =>
    list.filter((g) => g.id).map((g) => ({ id: g.id!, role: g.role, scope_kind: g.scope_kind as ScopeKind, scope_id: g.scope_id ?? undefined, scope_op: (g.scope_op as ScopeOp) || undefined }));
  const current = createMemo<ExistingGrant[]>(() => asGrants(grants.data ?? []));

  async function onSave(diff: { adds: GrantRef[]; removes: ExistingGrant[] }, step: Step, sent: SentGrant, order: SaveOrder) {
    // A stored grant names its role; a staged one holds the picked role's id.
    const isOwner = (g: GrantRef) => ((roles.data ?? []).find((r) => r.id === g.role)?.name ?? g.role) === "owner";
    await order(
      { added: diff.adds.some(isOwner), removed: diff.removes.some(isOwner) },
      async (owners) => {
        for (const r of diff.removes.filter((x) => owners === undefined || isOwner(x) === owners)) {
          await step(sent({ op: "remove", item: r }, revokeGroupGrant(props.id, r.id)), "the grant removals");
        }
      },
      async (owners) => {
        for (const a of diff.adds.filter((x) => owners === undefined || isOwner(x) === owners)) {
          await step(sent({ op: "add", item: a }, createGroupGrant(props.id, { role: a.role, scope_kind: a.scope_kind, scope_id: a.scope_kind === "all" ? undefined : a.scope_id, scope_op: a.scope_kind === "all" ? undefined : a.scope_op })), "the grants");
        }
      },
    );
  }

  const unreadGrants = () => !!grants.error && !grants.data;
  return (
    <>
    <Show when={unreadGrants()}>
      <LoadFailed what="grants" error={grants.error} retrying={grants.isFetching} onRetry={() => grants.refetch()} />
    </Show>
    <GrantBuilder
      userId={props.id}
      current={current()}
      roles={(roles.data ?? []).map((r) => ({ id: r.id, name: r.name, label: entityLabel(r), title: [r.description, `Grants: ${(r.effective_permissions ?? r.permissions).join(", ")}`].filter(Boolean).join("\n\n") }))}
      entities={scopes.entities}
      scopeName={scopes.scopeName}
      canGrant={props.editing && props.canGrant}
      canRevoke={props.editing && props.canRevoke}
      onSave={onSave}
      read={async () => asGrants(await listGroupGrants(props.id))}
      reread={() => revalidated(groupGrantsQuery.keyFor(props.id))}
      // Unread is not none: this is a statement about access (#4398).
      emptyText={grants.isPending ? "Loading…" : unreadGrants() ? "" : "No grants yet. Members of this group inherit nothing from it."}
      bind={props.onBind}
    />
    </>
  );
}

function GroupTitle(props: { id: string }) {
  const group = useRead(groupQuery, () => [props.id]);
  return <>{group.data ? groupName(group.data) : "User group"}</>;
}

export const groupBlade: BladeDef = {
  Title: (p) => <GroupTitle id={p.id} />,
  Body: (p) => <GroupDetail id={p.id} />,
};
