import { For, Show, createEffect, createMemo, createSignal, flush } from "solid-js";
import { baseline, changedFields, hasChanges, createUnsure, fieldMarks, rebase, type FieldMark } from "../lib/changes";
import { clicked, resettle, type Mark } from "../lib/staged";
import type { JSX } from "@solidjs/web";
import { revalidate } from "@solidjs/router";
import { revalidated, useRead } from "../lib/read";
import { awaiting, readPast, unconfirmed } from "../lib/unconfirmed";
import Button from "./Button";
import BladeField from "./BladeField";
import LabelPenField, { seedLabelPen } from "./LabelPenField";
import TagAdder from "./TagAdder";
import SlotsPanel from "./SlotsPanel";
import NoSlotSystems from "./NoSlotSystems";
import PropertiesPanel, { ownerPropertyBladeId, propertyBladeId } from "./PropertiesPanel";
import ReconciliationPanel from "./ReconciliationPanel";
import ResolutionPanel from "./ResolutionPanel";
import PlacementPanel from "./PlacementPanel";
import ServiceHoursPanel from "./ServiceHoursPanel";
import ReachabilityPanel from "./ReachabilityPanel";
import AlarmsPanel from "./AlarmsPanel";
import FormActionBar from "./FormActionBar";
import { useBlades, type BladeDestructive, type BladeEdit } from "../lib/blades";
import { bindSelectValue } from "../lib/selectvalue";
import { createPen } from "../lib/namegen";
import { can, useMe } from "../lib/auth";
import { describeError } from "../lib/format";
import { isRefusal } from "../api/client";
import { notSaved, whenGone } from "../lib/leave_guard";
import { entityLabel } from "../lib/entities";
import { listSystems, systemsQuery, updateSystem, renameSystem, checkSystemRename, type NameCheck } from "../lib/systems";
import { fleetViewQuery } from "../lib/fleet";
import { SYSTEM_SLOTS_PREFIX } from "../lib/system_slots";
import { MEMBERSHIP_KEYS, applyMembershipSteps, bindableSystemNodes, componentSystems, componentSystemsQuery, memberOutcome, stillDropped, planMembershipChanges, draftMember, draftAfterMove, type Dropped, type MemberClick, type MemberDraft, type MembershipStep } from "../lib/members";
import { listLocations, locationsQuery, updateLocation, moveLocation, renameLocation, checkLocationRename } from "../lib/locations";
import { listComponents, componentsQuery, updateComponent, renameComponent, resetComponentName, checkComponentRename } from "../lib/components";
import { standardsQuery } from "../lib/standards";
import { systemTypesQuery } from "../lib/system_types";
import { locationTypesQuery } from "../lib/location_types";
import { locationTreeNodes } from "../lib/location_tree";
import { productsQuery } from "../lib/products";
import { createSystem } from "../lib/systems";
import { createLocation } from "../lib/locations";
import { createComponent } from "../lib/components";
import TreeSelect from "./TreeSelect";
import LocationSelect from "./LocationSelect";
import FieldRow from "./FieldRow";
import CreateIdentity from "./CreateIdentity";
import SystemTypeSelect from "./SystemTypeSelect";
import MembershipsField from "./MembershipsField";
import { noneWords } from "./ListProblems";
import MoveEntity from "./MoveEntity";
import type { PickerOption } from "./ui/Picker";
import { Plus, RefreshCw } from "./icons";
import { bucketPhrase, nameBucket, penIncomplete } from "../lib/namegen";
import { entityNameError } from "../lib/names";
import { createFieldFocus, type FormProblem } from "../lib/form_problems";
import { labelDraftQuery, nameRefused, recoverFromMovedName, useLabelDraft } from "../lib/labeldraft";
import { pathTo, type TreeNode } from "../lib/treeselect";
import { createFormActions } from "../lib/formactions";

// EntityForm (#826 slice 1): the ONE form per fleet kind. The original blade
// vision, restored: view and edit are one component, and whether it renders
// in a blade, in the explorer's glance, or on the workspace's Configure tab
// is a matter of where the operator clicked. The host owns the edit slot
// (the blade's footer, the page's Footer, the glance's buttons) and hands it
// in; the form binds the slot's seed and save and renders its sections in a
// fixed order: Identity, Classification, Placement, the kind's panels, Tags.
// Every field keeps its own gate: editing begins on <kind>:update, the name
// stays read-only without <kind>:rename, the location's parent mover needs
// <kind>:move. One save model: a system or a component sends the rename first,
// so a refused name leaves the rest as it was; a location sends its type and
// its move before the rename, since they decide which names are taken. A save
// refused part way says what landed, and reads again in a finally.
//
// The kind panels (slots, properties, reconciliation, reachability, alarms)
// wire their drills through the ambient blade stack (useBlades), so any host
// that provides one renders them; fleetRegistry carries the blades they push.

export type EntityKind = "system" | "location" | "component";
export type FormHost = "page" | "blade" | "glance";

const SECTION = "flex flex-col gap-3";
const EYEBROW = "eyebrow";

// The name field with its advisory precheck: shared verbatim by the three
// kinds, differing only in which rename dry run it asks (ADR-3008).
function NameField(props: {
  slot: BladeEdit;
  name: () => string;
  setName: (v: string) => void;
  current: () => string;
  canRename: () => boolean;
  check: (name: string) => Promise<NameCheck>;
  extra?: () => JSX.Element;
}) {
  const [checking, setChecking] = createSignal(false);
  const [result, setResult] = createSignal<NameCheck | null>(null);
  const [checkError, setCheckError] = createSignal<string | null>(null);
  createEffect(props.name, () => { setResult(null); setCheckError(null); });
  async function runCheck() {
    setChecking(true);
    setCheckError(null);
    try {
      setResult(await props.check(props.name().trim()));
    } catch (e) {
      setCheckError(`Check failed: ${e instanceof Error ? e.message : 'Unknown error'}`);
      setResult(null);
    } finally {
      setChecking(false);
    }
  }
  const hint = () => {
    const err = checkError();
    if (err) return err;
    const r = result();
    if (!r) return undefined;
    if (r.valid && r.available) return "Available.";
    return r.reason ?? (r.available ? "That name is not valid here." : "Taken in this placement.");
  };
  return (
    <BladeField
      bind="name"
      mono
      edit={props.slot}
      value={props.current}
      draft={props.name}
      onInput={props.setName}
      info="The machine identifier addresses and integrations carry. Renaming breaks bookmarks and external references by design; the uuid never moves."
      hint={props.slot.editing() ? (props.canRename() ? hint() : "Renaming needs the rename permission; the name stays as it is.") : undefined}
      children={
        props.slot.editing() ? (
          props.canRename() ? (
            <span class="flex w-full gap-1.5">
              <input class="input input-bordered w-full font-data" value={props.name()} onInput={(e) => props.setName(e.currentTarget.value)} />
              <Button class="flex-none" loading={checking()} onClick={() => void runCheck()}>Check</Button>
              {props.extra?.()}
            </span>
          ) : (
            // The gate is per field (#826): without <kind>:rename the name reads
            // as a fact inside the edit face rather than as an input the save
            // would silently ignore.
            <span class="font-data text-sm">{props.current()}</span>
          )
        ) : undefined
      }
    />
  );
}

export default function EntityForm(props: {
  kind: EntityKind;
  id: string;
  // The host's edit slot: the form binds it and reads its editing state.
  slot: BladeEdit;
  host: FormHost;
  // The host's destructive action (the blade's Delete), folded into the same
  // bind so the slot carries the whole footer contract.
  destructive?: () => BladeDestructive | undefined;
}) {
  const me = useMe();
  const blades = useBlades();
  const slot = props.slot;
  const [err, setErr] = createSignal<string | null>(null);

  const systems = useRead(systemsQuery, () => props.kind !== "location" && ([] as const));
  const memberships = useRead(componentSystemsQuery, () => props.kind === "component" && ([props.id] as const));
  const locations = useRead(locationsQuery);
  const components = useRead(componentsQuery, () => props.kind === "component" && ([] as const));
  const standards = useRead(standardsQuery, () => props.kind === "system" && ([] as const));
  const systemTypes = useRead(systemTypesQuery, () => props.kind === "system" && ([] as const));
  const locationTypes = useRead(locationTypesQuery, () => props.kind === "location" && ([] as const));
  const products = useRead(productsQuery, () => props.kind === "component" && ([] as const));
  // A handle reads as its catalog row's label (#870): the operator's word for
  // a type, a standard or a product, never the machine identifier behind it.
  const labelIn = (list: { name: string; label?: string }[] | undefined, handle: string) => {
    const hit = (list ?? []).find((x) => x.name === handle);
    return hit ? entityLabel(hit) : handle;
  };

  // The list read this form finds its row in.
  const list = () => (props.kind === "system" ? systems : props.kind === "location" ? locations : components);
  const row = createMemo<Record<string, unknown> | undefined>(() => {
    return (list().data as { id: string }[] | undefined)?.find((r) => r.id === props.id) as Record<string, unknown> | undefined;
  });
  const raw = () => row() as { id: string; name: string; label?: string; label_generated?: boolean } | undefined;

  // What this row's reads answer for, after a write with no answer (#4439).
  // A refused read has nothing to show, so there is nothing of it to wait on.
  const reads = () => (props.kind === "component" && !isRefusal(memberships.error) ? [list(), memberships] : [list()]);
  createEffect(
    () => (unconfirmed(props.id), reads().map((r) => r.sentAt)),
    () => readPast(props.id, reads()),
  );
  // A Move this form is still waiting on says so on its own button.
  const [moveOut, setMoveOut] = createSignal(false, { ownedWrite: true });
  const checking = () => unconfirmed(props.id) && !slot.saving() && !moveOut();
  const checkFailed = () => reads().some((r) => r.error !== undefined);

  // Two answers, and both have to be yes. The permission says the caller may
  // do this to the kind SOMEWHERE; the row's own `actions` are the server's
  // answer for THIS row, computed from the same per-action scope the gateway
  // enforces. Gating on the permission alone offered Edit on a system outside
  // a scoped operator's update scope, and every Save was then a 403.
  //
  // Only for the verbs the server annotates (internal/api/rowactions.go):
  // create, update and delete on every row, and move on a system's. A row that
  // does not list any other verb has said nothing about it; reading the silence
  // as a refusal took rename and move away from the owner. A row carrying no
  // actions at all (an older read) falls back to the permission.
  const ROW_ANNOTATED = new Set(["create", "update", "delete", ...(props.kind === "system" ? ["move"] : [])]);
  const allowed = (action: string) => {
    if (!can(me.data, props.kind, action)) return false;
    const actions = row()?.actions;
    return ROW_ANNOTATED.has(action) && Array.isArray(actions) ? actions.includes(action) : true;
  };
  const canUpdate = () => allowed("update");
  const canRename = () => allowed("rename");
  const canMove = () => allowed("move");

  // Drafts, seeded on entering edit through the slot's own seeder.
  const pen = createPen();
  const [name, setName] = createSignal("");
  const [standard, setStandard] = createSignal("");
  const [systemType, setSystemType] = createSignal("");
  const [locationType, setLocationType] = createSignal("");
  const [parentName, setParentName] = createSignal("");
  const [initialParent, setInitialParent] = createSignal("");
  // Memberships (#767): staged until Save. `undefined` is "untouched", so the
  // field follows the server's primary (which may land after edit opens on a
  // deep link) until the operator picks; seeding resets it, with no effect.
  const [primaryDraft, setPrimaryDraft] = createSignal<string | undefined>(undefined);
  const [removedMembers, setRemovedMembers] = createSignal<ReadonlySet<string>>(new Set());
  // "Also serves..." (#1804): systems staged to be added, apart from the primary.
  const [addedMembers, setAddedMembers] = createSignal<ReadonlySet<string>>(new Set());
  // A chosen primary whose system was then taken out (lib/members MemberDraft).
  let lifted: string | undefined;
  // What the last move could not keep of those (#4397).
  const [dropped, setDropped] = createSignal<Dropped[]>([]);
  const memberDraft = (): MemberDraft => ({ primary: primaryDraft(), removed: removedMembers(), added: addedMembers(), lifted });
  const putDraft = (d: MemberDraft) => {
    setPrimaryDraft(d.primary);
    setRemovedMembers(d.removed);
    setAddedMembers(d.added);
    lifted = d.lifted;
  };
  const memberList = () => memberships.data ?? [];
  const serverPrimary = () => memberList().find((m) => m.primary)?.system_id ?? "";
  // Membership is its own verb (system:update on the system AND component:update
  // on the component, the same pair the create form's System field needs), and
  // the picker offers only systems the caller's update scope reaches.
  const mayWriteMembership = () => canUpdate() && can(me.data, "system", "update") && bindableSystemNodes(systems.data ?? []).length > 0;
  const membershipWhy = () => {
    // Systems not read yet, or not at all, say nothing about scope (#4490).
    if (mayWriteMembership() || (systems.data === undefined && can(me.data, "system", "update"))) return undefined;
    return !can(me.data, "system", "update")
      ? "Changing a component's systems needs system:update; the memberships stay as they are."
      : "None of the systems you can see is inside your system:update scope; the memberships stay as they are.";
  };

  // What the drafts held when seeded, so the slot can say whether the operator
  // has changed anything (the Configure tab asks before dropping them). The
  // staged memberships count: a primary picked back to the server's own is no
  // change, and an untouched primary never reads as one when the server's lands.
  const stagedPrimary = () => {
    const p = primaryDraft();
    return p === undefined || p === serverPrimary() ? null : p;
  };
  const draftState = () =>
    JSON.stringify([pen.overridden(), pen.value(), name(), standard(), systemType(), locationType(), parentName(), stagedPrimary(), [...removedMembers()].sort(), [...addedMembers()].sort()]);
  let seeded = "";
  // The fields as the form opened, which a save compares with (#4182).
  const fieldsOf = (rec: Record<string, unknown>) => ({
    name: rec.name as string,
    // What the label pen reads just after seeding: "" while the platform holds it.
    label: rec.label_generated ? "" : ((rec.label as string) ?? ""),
    standard_id: (rec.standard as string) ?? "",
    system_type_id: (rec.system_type as string) ?? "",
    location_type: (rec.location_type as string) ?? "",
    parent: (rec.parent_id as string) ?? "",
  });
  let opened = fieldsOf({});
  // A field, or a staged system change, whose write got no answer (#4184).
  type Sys = { id: string };
  // `read`: a Move stored part, or may have. It asks nothing of Save, which
  // still reads before it closes.
  type Unknown = FieldMark | ({ list: "system" } & Mark<Sys, Sys>) | { read: "move" };
  const unsure = createUnsure<Unknown>();
  // A system whose write got no answer remembers what was last asked of it.
  const clickSystem = (id: string, wants: boolean) =>
    unsure.amend((m) => ("list" in m ? clicked<{ id: string }, { id: string }>({ id }, wants, (a, b) => a.id === b.id)(m) : m));
  const clickMember = (c: MemberClick) => {
    clickSystem(c.system, c.click === "add" || c.click === "primary");
    putDraft(draftMember(memberDraft(), c, new Set(memberList().flatMap((m) => m.system_id ?? []))));
  };
  const droppedWords = (d: Dropped) => {
    const hit = (systems.data ?? []).find((s) => s.id === d.system);
    const name = hit ? entityLabel(hit) : d.system;
    return `Dropped by the move: ${d.change === "removal" ? `removing ${name}` : `making ${name} primary`}.`;
  };
  const systemName = (system: string) => {
    const hit = (systems.data ?? []).find((s) => s.id === system);
    return hit ? entityLabel(hit) : system;
  };
  // The primary's system, when the person may see it but not change it: a Move
  // would take the component out of it (#4485).
  const keptSystem = () => {
    const id = serverPrimary();
    return id && !bindableSystemNodes(systems.data ?? []).some((n) => n.id === id) ? systemName(id) : undefined;
  };
  // A later move adds to what an earlier one dropped; it does not replace it.
  const addDropped = (more: Dropped[]) =>
    setDropped((had) => [...had.filter((d) => !more.some((m) => m.change === d.change && m.system === d.system)), ...more]);
  // A move's line lasts while the form differs from what was dropped (#4397).
  // Only a list read since the move can say so: the one from before it, kept
  // while the reread runs or after it fails, can agree with a choice the move
  // did not keep.
  const [moving, setMoving] = createSignal(false);
  createEffect(
    () => (memberships.data && !memberships.error && !moving() ? { had: dropped(), shown: memberOutcome(memberList(), memberDraft()) } : undefined),
    (now) => {
      if (!now) return;
      const left = stillDropped(now.had, now.shown);
      if (left.length !== now.had.length) setDropped(left);
    },
  );
  // A choice about a system the component is no longer in (#4397).
  const gone = createMemo(() => (memberships.data ? memberOutcome(memberList(), memberDraft()).gone : []));
  const goneWords = (d: Dropped) => {
    const hit = (systems.data ?? []).find((s) => s.id === d.system);
    return `Dropped: making ${hit ? entityLabel(hit) : d.system} primary. The component is no longer in it.`;
  };
  // What the server has taken of a staged membership change is unstaged.
  const forget = (s: MembershipStep) => {
    const without = (set: ReadonlySet<string>) => new Set([...set].filter((id) => id !== s.system));
    // An add the chosen primary waits on stays until a read shows it stored.
    if (s.op === "add") {
      if (primaryDraft() !== s.system || memberList().some((m) => m.system_id === s.system)) setAddedMembers(without);
    }
    else if (s.op === "remove") {
      setRemovedMembers(without);
      if (primaryDraft() === "") setPrimaryDraft(undefined);
    } else if (s.op === "setPrimary") {
      setPrimaryDraft(undefined);
      // The system is stored too, even if the reread failed to show it.
      setAddedMembers(without);
    }
  };

  // Everything a write to this entity can have changed: the kind's list, the
  // fleet view, and for a component both ends of the membership relation (the
  // component's own list and every system's member list, which SystemZoom polls).
  // A move can also re-mint a platform-generated name and shifts the place
  // every breadcrumb and slot list reads, so the slots refresh too.
  const refresh = async () => {
    const key = props.kind === "system" ? systemsQuery.key : props.kind === "location" ? locationsQuery.key : componentsQuery.key;
    await revalidated([
      key,
      fleetViewQuery.key,
      ...(props.kind !== "location" ? [SYSTEM_SLOTS_PREFIX, systemsQuery.key] : []),
      ...(props.kind === "component" ? MEMBERSHIP_KEYS : []),
    ]);
  };

  // Move to... (#1804): the destinations, each told apart by where it is. A
  // place by its ancestors, a system or component by the place it sits in.
  const placeLabel = (locId?: string) => {
    const l = locId ? (locations.data ?? []).find((x) => x.id === locId || x.name === locId) : undefined;
    return l ? entityLabel(l) : undefined;
  };
  const ancestry = (parentId: string | null | undefined): string | undefined => {
    const out: string[] = [];
    for (let id = parentId, n = 0; id && n < 16; n++) {
      const l = (locations.data ?? []).find((x) => x.id === id);
      if (!l) break;
      out.unshift(entityLabel(l));
      id = l.parent_id;
    }
    return out.length ? out.join(" / ") : undefined;
  };
  const placeOptions = createMemo<PickerOption[]>(() => (locations.data ?? []).map((l) => ({ value: l.id, label: entityLabel(l), detail: ancestry(l.parent_id) })));
  const parentOptions = createMemo<PickerOption[]>(() => {
    const list = components.data as { id: string; name: string; label?: string; location_id?: string }[] | undefined;
    return (list ?? []).filter((r) => r.id !== props.id).map((r) => ({ value: r.id, label: entityLabel(r), detail: placeLabel(r.location_id) }));
  });
  const moveSystemOptions = createMemo<PickerOption[]>(() =>
    mayWriteMembership()
      ? bindableSystemNodes(systems.data ?? []).map((n) => ({ value: n.id, label: n.label, detail: placeLabel((systems.data ?? []).find((s) => s.id === n.id)?.location_id) }))
      : [],
  );

  slot.bind({
    // The selects these drafts fill are marked data-draft="kept": their value
    // also changes when a list loads late, which is nobody's change (#4377).
    dirty: () => draftState() !== seeded,
    // Editing begins on the update verb alone; a rename-only grant reads. The
    // rename call inside save keeps its own gate.
    // Nor on a row that may not be what is stored. A face already editing
    // keeps its Save, which reads before it writes.
    editable: () => canUpdate() && !!raw() && (slot.editing() || !unconfirmed(props.id)),
    seed: () => {
      const r = raw();
      if (!r) return;
      setErr(null);
      seedLabelPen(pen, r);
      setName(r.name);
      const rec = row()!;
      opened = fieldsOf(rec);
      unsure.clear();
      if (props.kind === "system") {
        setStandard((rec.standard as string) ?? "");
        setSystemType((rec.system_type as string) ?? "");
      }
      if (props.kind === "component") {
        putDraft({ primary: undefined, removed: new Set<string>(), added: new Set<string>(), lifted: undefined });
        setDropped([]);
      }
      if (props.kind === "location") {
        setLocationType((rec.location_type as string) ?? "");
        setParentName(opened.parent);
        setInitialParent(opened.parent);
      }
      // The drafts above only read back once the writes land.
      flush();
      seeded = draftState();
    },
    save: async (counted) => {
      const step: typeof counted = (write, part) => counted(awaiting(props.id, write), part);
      setErr(null);
      const r = raw();
      if (!r) return;
      const wanted = name().trim();
      const parent = parentName();
      // Compared with what was written, never with the row: after a failed read
      // the row is older than the last write (#4184).
      let renamed = false;
      let moved = false;
      let held = memberList();
      let added = addedMembers();
      let removed = removedMembers();
      // A choice the form has already dropped is not sent.
      let primary: string | undefined = memberOutcome(memberList(), memberDraft()).draft.primary;
      // What got no answer is read again before anything is compared with it; a
      // read that fails stops the Save.
      const settle = async () => {
        const read = (props.kind === "system" ? listSystems : props.kind === "location" ? listLocations : listComponents) as () => Promise<{ id: string }[]>;
        const got = await unsure.settle(async () => ({
          row: (await read()).find((x) => x.id === r.id) as Record<string, unknown> | undefined,
          members: props.kind === "component" ? await componentSystems(r.id) : [],
        }));
        if (!got) return;
        const fields = got.marks.filter((m) => "field" in m);
        if (got.now.row) {
          const before = { ...opened, parent: initialParent() };
          const now = fieldsOf(got.now.row);
          rebase(before, { name: wanted, label: pen.value(), standard_id: standard(), system_type_id: systemType(), location_type: locationType(), parent }, fields, now);
          opened = before;
          setInitialParent(before.parent);
          flush();
        }
        if (props.kind !== "component") return;
        held = got.now.members;
        const stored = held.find((m) => m.primary)?.system_id ?? "";
        const ids = (list: Iterable<string>): Sys[] => [...list].map((id) => ({ id }));
        // The primary asked for is one of the systems asked for.
        const next = resettle(
          { adds: ids([...added, ...(primary ? [primary] : [])]), removes: ids(removed) },
          got.marks.filter((m) => "list" in m), ids(held.map((m) => m.system_id ?? "")), (a, b) => a.id === b.id, (c) => c,
        );
        // A system asked for by name stays one, chosen as primary or not.
        added = new Set(next.adds.map((x) => x.id).filter((id) => id !== primary || added.has(id)));
        removed = new Set(next.removes.map((x) => x.id));
        const main = fields.find((m) => m.field === "primary");
        // Nothing to send for the primary: it is stored, or it is someone else's.
        if (main && primary !== undefined && baseline(main, stored, primary) === primary) primary = undefined;
        setAddedMembers(added);
        setRemovedMembers(removed);
        setPrimaryDraft(primary);
      };
      // Addressed by uuid throughout (#627): a duplicate name in another
      // placement is legal, and the route carries the id a rename never moves.
      const update = (props.kind === "system" ? updateSystem : props.kind === "location" ? updateLocation : updateComponent) as (id: string, body: object) => Promise<unknown>;
      const rewrite: (id: string, to: string) => Promise<unknown> = props.kind === "system" ? renameSystem : props.kind === "location" ? renameLocation : renameComponent;
      const said: Record<string, string> = { label: "the label", standard_id: "the standard", system_type_id: "the type", location_type: "the type" };
      const done: (() => void)[] = [];
      const patch = async (from: Partial<typeof opened>, to: Partial<typeof opened>) => {
        const changed = changedFields(from, to);
        if (!hasChanges(changed)) return;
        await step(unsure.sent(fieldMarks(opened, changed), update(r.id, changed)), Object.keys(changed).map((k) => said[k]));
        // What landed is what a retry compares with, should a later step fail.
        Object.assign(opened, changed);
      };
      const rename = async () => {
        if (!renamed) return;
        await step(unsure.sent({ field: "name", sent: wanted, was: opened.name }, rewrite(r.id, wanted)), "the new name");
        opened.name = wanted;
      };
      try {
        if (unsure.any()) await settle();
        renamed = canRename() && wanted !== opened.name;
        moved = props.kind === "location" && canMove() && parent !== initialParent();
        // The rename goes first, so a refused name leaves the rest as it was
        // (#4184). A location's type and move come before it: they decide which
        // names are taken where it lands.
        if (props.kind === "system") {
          await rename();
          await patch(
            { label: opened.label, standard_id: opened.standard_id, system_type_id: opened.system_type_id },
            { label: pen.value(), standard_id: standard(), system_type_id: systemType() },
          );
        } else if (props.kind === "location") {
          // With a new name in hand the label waits for it.
          const first = renamed ? [] : (["label"] as const);
          await patch(
            { location_type: opened.location_type, ...(first.length ? { label: opened.label } : {}) },
            { location_type: locationType(), ...(first.length ? { label: pen.value() } : {}) },
          );
          // The move posts the parent's uuid (#627): the API dual-accepts, and
          // a name would 409 on the legal duplicate.
          if (moved) {
            await step(unsure.sent({ field: "parent", sent: parent, was: initialParent() }, moveLocation(r.id, parent)), "the new parent");
            setInitialParent(parent);
          }
          await rename();
          await patch({ label: opened.label }, { label: pen.value() });
        } else {
          await rename();
          await patch({ label: opened.label }, { label: pen.value() });
          // Membership is its own verb, not a field on the patch.
          if (mayWriteMembership()) {
            // A step for the primary chosen is unknown as the primary too; the
            // remove that clears it is only that, not a chip taken out.
            const was = held.find((m) => m.primary)?.system_id ?? "";
            const markOf = (s: MembershipStep): Unknown[] => {
              const main: Unknown = { field: "primary", sent: primary ?? "", was };
              if (s.op === "setPrimary") return [main];
              const item: Unknown = { list: "system", op: s.op === "remove" ? "remove" : "add", item: { id: s.system } };
              if (s.op === "remove" && !removed.has(s.system)) return [main];
              return primary === s.system ? [item, main] : [item];
            };
            for (const s of planMembershipChanges(held, primary, removed, added)) {
              await applyMembershipSteps(r.id, [s], (write) => step(unsure.sent(markOf(s), write), "the systems"), systemName);
              done.push(() => forget(s));
            }
          }
        }
      } finally {
        // The kind's list AND the fleet view: Explore's cards, the blade's own
        // title and the workspace header all read the view, so refreshing the
        // list alone left the old label, name or placement drawn behind a form
        // that had just saved the new one. A refused save reads them too: what
        // landed before the refusal is what the page must show.
        await refresh();
        done.forEach((f) => f());
      }
    },
    destructive: props.destructive,
  });

  // A parent the location may move under: one of its own (stored) type's
  // allowed_parent_types, empty meaning unconstrained. Reading the stored type
  // rather than the in-progress draft avoids a picker that invalidates itself
  // mid-edit; a final mismatch still surfaces from the server through the save
  // error. Its own subtree is LocationSelect's excludeSubtreeOf.
  const allowedParentTypes = createMemo(() => (locationTypes.data ?? []).find((t) => t.name === (row()?.location_type as string))?.allowed_parent_types ?? []);
  const legalParent = (l: { location_type: string }) => allowedParentTypes().length === 0 || allowedParentTypes().includes(l.location_type);
  const parentHint = () => {
    const allowed = (locationTypes.data ?? []).find((t) => t.name === (row()?.location_type as string))?.allowed_parent_types ?? [];
    if (!allowed.length) return undefined;
    const label = (nm: string) => {
      const r = (locationTypes.data ?? []).find((t) => t.name === nm);
      return r ? entityLabel(r) : nm;
    };
    return `Restricted to: ${allowed.map(label).join(", ")}.`;
  };

  // The rename check is the rename itself with validate_only, addressed by the
  // row's own id: it answers in the rename's permission and scopes, so a grant
  // on this row alone gets an answer even where it cannot read the row's
  // placement (#3008).
  const check = (n: string) => {
    const id = raw()?.id ?? props.id;
    if (props.kind === "system") return checkSystemRename(id, n);
    if (props.kind === "location") return checkLocationRename(id, n);
    return checkComponentRename(id, n);
  };

  async function doReset() {
    const r = raw();
    if (!r) return;
    try {
      const updated = await resetComponentName(r.id);
      setName(updated.name);
      await revalidated(componentsQuery.key);
    } catch (e) {
      setErr(describeError(e));
    }
  }

  // The kind's panels, wired through the ambient stack so they work in any host.
  const panels = (): JSX.Element => {
    const id = props.id;
    if (props.kind === "system") {
      return (
        <>
          <SlotsPanel system={id} canUpdate={slot.editing() && canUpdate()} />
          <NoSlotSystems system={id} canUpdate={slot.editing() && canUpdate()} />
          <ReconciliationPanel system={id} />
          <PropertiesPanel system={id} edit={slot} onOpen={(property) => blades.push({ kind: "property-resolution", id: ownerPropertyBladeId({ kind: "system", name: id }, property) })} />
        </>
      );
    }
    if (props.kind === "location") {
      return <PropertiesPanel location={id} edit={slot} onOpen={(property) => blades.push({ kind: "property-resolution", id: ownerPropertyBladeId({ kind: "location", name: id }, property) })} />;
    }
    return (
      <>
        <ReconciliationPanel component={id} />
        <ResolutionPanel component={id} />
        <PropertiesPanel component={id} edit={slot} onOpen={(property) => blades.push({ kind: "property-resolution", id: propertyBladeId(id, property) })} />
        <ReachabilityPanel
          name={id}
          onAdd={can(me.data, "endpoint", "create") ? () => blades.push({ kind: "endpoint-create", id }) : undefined}
          onOpenEndpoint={can(me.data, "endpoint", "read") ? (ifid) => blades.push({ kind: "endpoint", id: ifid }) : undefined}
        />
        <AlarmsPanel component={id} canUpdate={slot.editing() && canUpdate()} canAcknowledge={can(me.data, "alarm", "acknowledge")} canSnooze={can(me.data, "alarm", "snooze")} />
      </>
    );
  };

  return (
    <section data-testid="entity-form" class={["flex flex-col gap-5", { "p-4": props.host === "page" }]}>
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
      </Show>
      <Show when={raw() && checking()}>
        <div role="status" data-testid="unconfirmed" class="flex items-center gap-2 text-sm text-warning">
          <Show when={checkFailed()} fallback={<span>Checking what was saved…</span>}>
            <span>Could not check what was saved.</span>
            <Button reads size="xs" icon={RefreshCw} onClick={() => reads().forEach((r) => r.refetch())}>Retry</Button>
          </Show>
        </div>
      </Show>
      <Show
        when={raw()}
        fallback={
          <Show when={list().error} fallback={<div class="skeleton h-24 w-full" />}>
            {(e) => (
              <div role="alert" class="alert alert-error alert-soft text-sm">
                <span>Could not read this {props.kind}: {describeError(e())}</span>
                <Button reads size="xs" icon={RefreshCw} loading={list().isFetching} onClick={() => list().refetch()}>Retry</Button>
              </div>
            )}
          </Show>
        }
      >
        <div class={SECTION}>
          <span class={EYEBROW}>Identity</span>
          <Show
            when={slot.editing()}
            fallback={<BladeField bind="label" edit={slot} value={() => (raw() ? entityLabel(raw()!) : "")} />}
          >
            <LabelPenField pen={pen} entity={() => raw()!} placeholder="Operator label" />
          </Show>
          <NameField
            slot={slot}
            name={name}
            setName={setName}
            current={() => raw()?.name ?? ""}
            canRename={canRename}
            check={check}
            extra={props.kind === "component" && canRename() ? () => <Button class="flex-none" onClick={() => void doReset()}>Reset</Button> : undefined}
          />
        </div>

        <div class={SECTION}>
          <span class={EYEBROW}>Classification</span>
          <Show when={props.kind === "system"}>
            <BladeField label="System type" lists={[["system types", systemTypes]]} edit={slot} value={() => (row()?.system_type ? labelIn(systemTypes.data, row()!.system_type as string) : "Unclassified")}
              children={slot.editing() ? (
                // The catalogs answer after ?edit=1 opened the editor on a deep
                // link, and a <select> keeps no value it has no option for, so
                // the selects take their value through the shared binder
                // (lib/selectvalue.ts, #772/#782).
                <select data-draft="kept" ref={bindSelectValue(systemType, () => systemTypes.data)} class="select select-bordered w-full" onChange={(e) => setSystemType(e.currentTarget.value)}>
                  <option value="">Unclassified</option>
                  <For each={systemTypes.data ?? []}>{(t) => <option value={t.name}>{entityLabel(t)}</option>}</For>
                </select>
              ) : undefined}
            />
            <BladeField label="Standard" lists={[["standards", standards]]} edit={slot} value={() => (row()?.standard ? labelIn(standards.data, row()!.standard as string) : "None (a one-off system)")}
              info="The contract this system is built to. Clearing it makes the system a one-off."
              children={slot.editing() ? (
                <select data-draft="kept" ref={bindSelectValue(standard, () => standards.data)} class="select select-bordered w-full" onChange={(e) => setStandard(e.currentTarget.value)}>
                  <option value="">None (a one-off system)</option>
                  <For each={standards.data ?? []}>{(st) => <option value={st.name}>{entityLabel(st)}</option>}</For>
                </select>
              ) : undefined}
            />
          </Show>
          <Show when={props.kind === "location"}>
            <BladeField label="Location type" lists={[["location types", locationTypes]]} edit={slot} value={() => labelIn(locationTypes.data, (row()?.location_type as string) ?? "")}
              children={slot.editing() ? (
                <select data-draft="kept" ref={bindSelectValue(locationType, () => locationTypes.data)} class="select select-bordered w-full" onChange={(e) => setLocationType(e.currentTarget.value)}>
                  <For each={locationTypes.data ?? []}>{(t) => <option value={t.name}>{entityLabel(t)}</option>}</For>
                </select>
              ) : undefined}
            />
          </Show>
          <Show when={props.kind === "component"}>
            <BladeField label="Product" edit={slot} value={() => labelIn(products.data, (row()?.product as string) || "generic-device")}
              info="Fixed at creation: a component is the product it is. Replacing hardware is a new component."
            />
          </Show>
        </div>

        <div class={SECTION}>
          <span class={EYEBROW}>Placement</span>
          <Show when={props.kind === "location"} fallback={
            <>
              <BladeField label="Location" edit={slot} value={() => placementLine(props.kind, row(), locations.data)} />
              <Show when={slot.editing() && canMove()}>
                <MoveEntity
                  kind={props.kind as "component" | "system"}
                  id={props.id}
                  currentPlace={((row()?.location_id ?? row()?.location) as string | undefined) ?? undefined}
                  currentParent={(row()?.parent_id as string | undefined) ?? undefined}
                  places={placeOptions()}
                  parents={parentOptions()}
                  systems={props.kind === "component" ? moveSystemOptions() : undefined}
                  members={props.kind === "component" ? memberList() : undefined}
                  kept={props.kind === "component" ? keptSystem() : undefined}
                  reads={{ place: [["locations", locations]], system: [["systems", systems]] }}
                  onWaiting={setMoveOut}
                  onMoved={async (moved) => {
                    setMoving(true);
                    // A move to another system takes over what it did: those
                    // marks and drafts go, and the rest wait for Save (#4397).
                    // A move elsewhere leaves the memberships alone.
                    if (moved) {
                      const done = new Set([moved.to, ...moved.left]);
                      unsure.amend((m) => (("list" in m && done.has(m.item.id)) || ("field" in m && m.field === "primary") ? undefined : m));
                      const next = draftAfterMove(memberDraft(), moved);
                      putDraft(next.draft);
                      addDropped(next.dropped);
                    }
                    await refresh();
                    setMoving(false);
                  }}
                  onPartial={async (to) => {
                    setMoving(true);
                    unsure.keep({ read: "move" });
                    // A waiting removal this takes back is always named.
                    const gone: Dropped[] = [];
                    const takeBack = (system: string | undefined) => {
                      if (!system || !removedMembers().has(system)) return;
                      gone.push({ change: "removal", system });
                      setRemovedMembers((prev) => new Set([...prev].filter((id) => id !== system)));
                    };
                    // They chose it, so it is wanted, whether or not the read
                    // below works: a removal still unanswered gives way.
                    if (to) {
                      clickSystem(to, true);
                      takeBack(to);
                    }
                    // Keep the staged changes: Save skips the ones already stored.
                    // Only a primary the move itself changed outdates the draft.
                    const primary = () => memberList().find((m) => m.primary)?.system_id;
                    const was = primary();
                    await refresh();
                    const now = primary();
                    if (props.kind === "component" && now !== was) {
                      const chosen = primaryDraft();
                      if (chosen !== undefined && chosen !== was && chosen !== now) gone.push({ change: "primary", system: chosen });
                      setPrimaryDraft(undefined);
                      takeBack(now);
                    }
                    addDropped(gone);
                    setMoving(false);
                  }}
                />
                <Show when={dropped().length > 0}>
                  <div role="status" data-testid="move-dropped" class="text-xs text-warning">
                    <For each={dropped()}>{(d) => <p>{droppedWords(d)}</p>}</For>
                  </div>
                </Show>
              </Show>
            </>
          }>
            <BladeField label="Parent" edit={slot}
              value={() => {
                const parentID = (row()?.parent_id as string) ?? "";
                const parent = (locations.data ?? []).find((l) => l.id === parentID);
                return parent ? entityLabel(parent) : "Root";
              }}
              info="Moving re-parents the subtree and re-scopes who can see it: its own authorization act, gated by location:move."
              hint={parentHint()}
              children={slot.editing() && canMove() && locations.data ? (
                // The location's own subtree is left out (the server refuses
                // the cycle anyway), and a location its type may not sit under
                // stays in the tree, disabled, so the places beneath it keep
                // their nesting.
                <LocationSelect
                  value={parentName()}
                  onChange={setParentName}
                  excludeSubtreeOf={props.id}
                  pickable={legalParent}
                  rootLabel={initialParent() === "" ? "Root (current)" : undefined}
                />
              ) : undefined}
            />
          </Show>
          {/* Who collects what is placed here, set once for it (#3514): after where it sits. */}
          <Show when={props.kind === "location" || props.kind === "component"}>
            <PlacementPanel kind={props.kind as "location" | "component"} id={props.id} canEdit={slot.editing() && canUpdate()} />
          </Show>
          {/* The hours it is in service, assigned once for it (#4172). */}
          <Show when={props.kind === "location" || props.kind === "system"}>
            <ServiceHoursPanel kind={props.kind as "location" | "system"} id={props.id} canEdit={slot.editing() && canUpdate()} />
          </Show>
        </div>

        <Show when={props.kind === "component"}>
          <div class={SECTION}>
            <span class={EYEBROW}>Systems</span>
            <MembershipsField
              slot={slot}
              reading={memberships.isPending}
              lost={memberships.data === undefined ? memberships.error : undefined}
              onRetry={() => void memberships.refetch()}
              members={memberList}
              systems={() => systems.data ?? []}
              systemLists={[["systems", systems]]}
              writable={mayWriteMembership}
              why={membershipWhy}
              primary={primaryDraft}
              onPrimary={(id) => clickMember({ click: "primary", system: id })}
              removed={removedMembers}
              onRemove={(id) => clickMember({ click: "remove", system: id })}
              added={addedMembers}
              onAdd={(id) => clickMember({ click: "add", system: id })}
              onUnadd={(id) => clickMember({ click: "unadd", system: id })}
              placeOf={(sy) => placeLabel(sy.location_id)}
            />
            <Show when={slot.editing() && gone().length > 0}>
              <div role="status" data-testid="systems-gone" class="text-xs text-warning">
                <For each={gone()}>{(d) => <p>{goneWords(d)}</p>}</For>
              </div>
            </Show>
          </div>
        </Show>

        {/* The kind's panels are configuration (slots, properties and their
            cascade, reconciliation, endpoints), in every host: a blade shows
            what the page shows (#2423). */}
        <div class={SECTION}>{panels()}</div>

        <div class={SECTION}>
          <TagAdder kind={props.kind} name={props.id} canUpdate={slot.editing() && canUpdate()} canCreateKey={can(me.data, "tag", "create")} />
        </div>
      </Show>
    </section>
  );
}

function placementLine(kind: EntityKind, rec: Record<string, unknown> | undefined, locations?: { id: string; name: string; label?: string }[]): string {
  if (!rec) return "";
  void kind;
  // Resolved by the uuid alone. A location the reader may not open comes with
  // its name and label and no uuid (#3869), and its bare name could be another
  // location's too.
  const loc = rec.location_id ? (locations ?? []).find((l) => l.id === rec.location_id) : undefined;
  if (loc) return entityLabel(loc);
  return rec.location ? entityLabel({ name: rec.location as string, label: rec.location_label as string | undefined }) : "Unplaced";
}

// ---------------------------------------------------------------------------
// Create: the same form, empty. What and where come BEFORE identity, because
// they are what the naming and labelling rules read (a stem from the
// classification, an ordinal from the placement bucket), and both identity
// fields open locked on the value the platform will use (#688, #699, #702).
// The three create pages used to carry three near-identical copies of this;
// one lives here now, and the explorer's "+ here" creates reuse it with the
// placement prefilled (`under`).

const KIND_NOUN: Record<EntityKind, string> = { system: "system", location: "location", component: "component" };

export function EntityCreateForm(props: {
  kind: EntityKind;
  // A location uuid to prefill placement with: the explorer's create-where-you-stand.
  under?: string;
  onCreated: (created: { id: string }) => void;
  onCancel: () => void;
}) {
  const me = useMe();
  const isSystem = () => props.kind === "system";
  const isLocation = () => props.kind === "location";
  const isComponent = () => props.kind === "component";

  const locations = useRead(locationsQuery);
  const systems = useRead(systemsQuery, () => !isLocation() && ([] as const));
  const components = useRead(componentsQuery, () => isComponent() && ([] as const));
  const products = useRead(productsQuery, () => isComponent() && ([] as const));
  const standards = useRead(standardsQuery, () => isSystem() && ([] as const));
  const systemTypes = useRead(systemTypesQuery, () => isSystem() && ([] as const));
  // Every create reads the catalog for a location's type list. The placement
  // pickers are LocationSelect, which reads it again from the same cache key.
  const locationTypes = useRead(locationTypesQuery);

  // The same tree LocationSelect draws, keyed and valued on uuid (#627), read
  // here only for the placement context line beside the name (pathTo).
  const locationItems = createMemo<TreeNode[]>(() => locationTreeNodes(locations.data ?? [], locationTypes.data ?? []));
  // The systems a new one may be made inside: those the person may update.
  const outerSystemItems = createMemo<TreeNode[]>(() => (systems.data ?? []).filter((sy) => sy.actions?.includes("update")).map((sy) => ({ id: sy.id, value: sy.id, label: entityLabel(sy) })));
  const componentItems = createMemo<TreeNode[]>(() => (components.data ?? []).map((c) => ({ id: c.id, value: c.id, label: entityLabel(c), parentId: c.parent_id })));
  // The systems a component may be bound to on create: those the caller's
  // system:update SCOPE actually reaches (#707), so the form never offers a
  // choice the platform refuses on submit.
  const bindableSystemItems = createMemo<TreeNode[]>(() => bindableSystemNodes(systems.data ?? []));
  const mayBindSystem = () => can(me.data, "system", "update") && bindableSystemItems().length > 0;
  const bindNeedsPermission = () => !can(me.data, "system", "update");
  const standardOptions = createMemo(() => standards.data ?? []);
  const productOptions = createMemo(() => products.data ?? []);

  const displayPen = createPen();
  const namePen = createPen();
  const [standard, setStandard] = createSignal("");
  const [systemType, setSystemType] = createSignal("");
  const [locationType, setLocationType] = createSignal("");
  const [location, setLocation] = createSignal(isLocation() ? "" : (props.under ?? ""));
  const [parent, setParent] = createSignal(isLocation() ? (props.under ?? "") : "");
  const [system, setSystem] = createSignal("");
  const [product, setProduct] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [formErr, setFormErr] = createSignal<string | null>(null);

  // The name and the label the platform would write, both rendered by the one
  // engine on the server (ADR-0098, #702) from the same body this form posts.
  // Asked only once the classification is chosen where the classification is
  // what names it. A system is also asked once its name is typed, since the
  // global rule may still render a label for an unclassified one; with neither,
  // the answer is a known 422 and the browser would log it as a failed request
  // (#1548), so the form states the refusal itself (unclassifiedSystem below).
  const unclassifiedSystem = () => isSystem() && !systemType() && namePen.value().trim() === "";
  // A location type with no name rule cannot mint a name, and the shipped
  // vocabulary is all of them (#2465): the type list says so (name_rule absent),
  // so the form states the refusal itself rather than ask for a guaranteed 422.
  const unnamedLocation = () => {
    if (!isLocation() || namePen.value().trim() !== "") return false;
    const t = (locationTypes.data ?? []).find((x) => x.name === locationType().trim());
    return !!t && !t.name_rule;
  };
  const labelDraft = useLabelDraft(() => {
    if (isSystem()) {
      if (unclassifiedSystem()) return null;
      return { kind: "system" as const, body: { system_type_id: systemType() || undefined, standard_id: standard() || undefined, name: namePen.value().trim() || undefined, member_of: parent() || undefined, location: location() || undefined } };
    }
    if (isLocation()) {
      return locationType().trim() && !unnamedLocation()
        ? { kind: "location" as const, body: { location_type: locationType().trim(), name: namePen.value().trim() || undefined, parent: parent() || undefined } }
        : null;
    }
    return product()
      ? { kind: "component" as const, body: { product: product(), name: namePen.value().trim() || undefined, parent: parent() || undefined, location: location() || undefined, system: system() || undefined } }
      : null;
  });

  // A system is named at its location: the one chosen, else that of the system
  // it is made inside.
  const systemPlace = () => location() || (systems.data ?? []).find((sy) => sy.id === parent())?.location_id || "";
  const bucket = createMemo(() => (isLocation() ? nameBucket(parent()) : isSystem() ? nameBucket("", systemPlace()) : nameBucket(parent(), location())));
  const bucketText = createMemo(() => {
    const b = bucket();
    if (isLocation()) return bucketPhrase("location", b, pathTo(locationItems(), b.id));
    const path = b.under === "parent" ? pathTo(componentItems(), b.id) : b.under === "location" ? pathTo(locationItems(), b.id) : [];
    return bucketPhrase(props.kind, b, path);
  });

  // Refused after the person left, it is still reported (#4180).
  const gone = whenGone();

  async function create() {
    setBusy(true);
    setFormErr(null);
    const nm = namePen.value().trim();
    // An empty name is OMITTED rather than posted as "": omitted is "generate
    // one", where "" is a name of nothing the API refuses. The create response
    // is bound by id (#627): the locally typed name is not a reliable handle.
    try {
      let created: { id: string };
      if (isSystem()) {
        created = await createSystem({ name: nm || undefined, expected_name: nm ? undefined : labelDraft.data?.name, standard_id: standard() || undefined, system_type_id: systemType() || undefined, label: displayPen.value().trim() || undefined, location: location() || undefined, member_of: parent() || undefined });
        await revalidated([systemsQuery.key, fleetViewQuery.key]);
      } else if (isLocation()) {
        created = await createLocation({ name: nm || undefined, expected_name: nm ? undefined : labelDraft.data?.name, location_type: locationType().trim(), label: displayPen.value().trim() || undefined, parent: parent() || undefined });
        await revalidated([locationsQuery.key, fleetViewQuery.key]);
      } else {
        created = await createComponent({ name: nm || undefined, expected_name: nm ? undefined : labelDraft.data?.name, label: displayPen.value().trim() || undefined, system: system() || undefined, location: location() || undefined, parent: parent() || undefined, product: product() });
        await revalidated([componentsQuery.key, fleetViewQuery.key]);
      }
      props.onCreated(created);
    } catch (er) {
      if (gone()) return void notSaved(`The ${KIND_NOUN[props.kind]} was not created.`, er);
      setFormErr(await recoverFromMovedName(er, async () => revalidate(labelDraftQuery.key)));
      setBusy(false);
    }
  }

  const placeholders = () => {
    if (isSystem()) return { name: "main-stage", display: "Main Stage" };
    if (isLocation()) return { name: "north-wing", display: "North Wing" };
    return { name: "mic-2 (optional)", display: "Ceiling Mic 2" };
  };

  const formActions = createFormActions();
  const focus = createFieldFocus();
  // What a submit is missing, in the order the form shows it (#2440). The bar
  // names each one beside the actions and focuses the first; the fields show
  // their own message once an attempt was made.
  const problems = createMemo<FormProblem[]>(() => {
    const out: FormProblem[] = [];
    if (isLocation() && !locationType().trim()) out.push({ key: "locationType", label: "Location type", message: "Choose a location type." });
    if (isComponent() && !product()) out.push({ key: "product", label: "Product", message: "Choose a product." });
    // A typed name the server would refuse is said here, in words, and not sent.
    const badName = entityNameError(namePen.value().trim());
    if (badName) out.push({ key: "name", label: "Name", message: badName });
    // Not while the platform is still answering the name: nothing is missing yet.
    else if (!(labelDraft.isFetching && namePen.value().trim() === "") && penIncomplete(!!labelDraft.data?.name, namePen)) out.push({ key: "name", label: "Name", message: "Type a name, or choose what lets the platform name it." });
    return out;
  });
  const shown = (key: string) => (formActions.attempted() ? problems().find((x) => x.key === key)?.message : undefined);
  formActions.bind({
    submitLabel: `Create ${KIND_NOUN[props.kind]}`,
    submitIcon: Plus,
    submit: create,
    busy,
    // Held while the platform is still naming it: a submit now would post
    // neither a name nor the draft's expected_name. A wait, not a gap, so
    // nothing is listed as missing.
    disabled: () => labelDraft.isFetching && namePen.value().trim() === "",
    problems,
    problemsAction: `create the ${KIND_NOUN[props.kind]}`,
    focusField: (k) => focus.focus(k),
    cancel: props.onCancel,
    cancelLabel: "Cancel",
  });

  return (
    <form
      data-testid="entity-create-form"
      class="flex flex-col gap-5"
      onSubmit={(e) => {
        // sr-only submit button below gives the form a default submit target so
        // Enter in a text field fires this handler; the bar's trigger names
        // what is missing instead of submitting an incomplete form.
        e.preventDefault();
        formActions.trigger();
      }}
    >
      <div class="flex items-center gap-2">
        <h2 class="text-lg font-semibold tracking-tight">New {KIND_NOUN[props.kind]}</h2>
        <span class="badge badge-warning badge-sm">Draft</span>
      </div>
      <Show when={formErr()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{formErr()}</span></div>
      </Show>

      <div class="flex flex-col gap-1.5">
        <span class={EYEBROW}>Classification</span>
        <div class="flex flex-col gap-3">
          <Show when={isSystem()}>
            <FieldRow read={[["system types", systemTypes]]} label="Type" hint="What this system is for (meeting, teaching, signage). Separate from the standard: the type is what it IS, the standard is what it is built to. It is also where a generated name's stem comes from.">
              <SystemTypeSelect types={systemTypes.data ?? []} value={systemType()} onChange={setSystemType} emptyLabel="Unclassified" />
            </FieldRow>
            <FieldRow label="Standard" hint="The contract this system is built to. Optional." read={[["standards", standards]]}>
              <select class="select select-bordered w-full" value={standard()} onChange={(e) => setStandard(e.currentTarget.value)}>
                <option value="">None (a one-off system)</option>
                <For each={standardOptions()}>{(st) => <option value={st.name}>{st.label}</option>}</For>
              </select>
            </FieldRow>
          </Show>
          <Show when={isLocation()}>
            <FieldRow label="Location type" read={[["location types", locationTypes]]} hint="What kind of location this is. It decides which parents are legal, and whether the platform can name it.">
              <select ref={focus.register("locationType")} class={["select select-bordered w-full", { "select-error": !!shown("locationType") }]} aria-invalid={!!shown("locationType") ? "true" : "false"} value={locationType()} onChange={(e) => setLocationType(e.currentTarget.value)}>
                <option value="" disabled>Select a type…</option>
                <For each={locationTypes.data}>{(t) => <option value={t.name}>{t.label}</option>}</For>
              </select>
              <Show when={shown("locationType")}><p class="mt-1 text-xs text-error">{shown("locationType")}</p></Show>
            </FieldRow>
          </Show>
          <Show when={isComponent()}>
            <FieldRow label="Product" read={[["products", products]]} hint="What this component is an instance of. Required; use a generic until a real product is modeled.">
              <select ref={focus.register("product")} class={["select select-bordered w-full", { "select-error": !!shown("product") }]} aria-invalid={!!shown("product") ? "true" : "false"} value={product()} onChange={(e) => setProduct(e.currentTarget.value)}>
                <option value="" disabled>Choose a product…</option>
                <For each={productOptions()}>{(pr) => <option value={pr.name}>{pr.label}</option>}</For>
              </select>
              <Show when={shown("product")}><p class="mt-1 text-xs text-error">{shown("product")}</p></Show>
            </FieldRow>
          </Show>
        </div>
      </div>

      <div class="flex flex-col gap-1.5">
        <span class={EYEBROW}>Placement</span>
        <Show when={isSystem()}>
          <div class="grid grid-cols-2 gap-3">
            <FieldRow label="Location">
              <LocationSelect value={location()} onChange={setLocation} rootLabel="None" />
            </FieldRow>
            <FieldRow label="Inside system" read={[["systems", systems]]}>
              <TreeSelect items={outerSystemItems()} value={parent()} onChange={setParent} rootLabel="None" />
            </FieldRow>
          </div>
        </Show>
        <Show when={isLocation()}>
          <div class="grid grid-cols-2 gap-3">
            <FieldRow label="Parent">
              <LocationSelect value={parent()} onChange={setParent} rootLabel="Root (no parent)" />
            </FieldRow>
          </div>
        </Show>
        <Show when={isComponent()}>
          <div class="grid grid-cols-2 gap-3">
            {/* A system on a create is the component's primary MEMBERSHIP, gated
                on system:update and resolved in that scope (#707). The slot keeps
                the grid and explains itself instead of vanishing, naming whichever
                of the two layers is the thing to ask for. */}
            <Show
              when={mayBindSystem()}
              fallback={
                systems.data === undefined && !bindNeedsPermission() ? (
                  <FieldRow label="System" read={[["systems", systems]]}>
                    <input class="input input-bordered w-full" disabled placeholder={noneWords([["systems", systems]], "None")} />
                  </FieldRow>
                ) :
                <div class="flex flex-col gap-1">
                  <span class="text-[12px] font-medium text-base-content/70">System</span>
                  <Show
                    when={bindNeedsPermission()}
                    fallback={<p class="text-xs text-muted">Putting a component in a system writes that system's membership, and none of the systems you can see is inside your <code>system:update</code> scope. Create it here, and someone whose grant covers the system can add it after.</p>}
                  >
                    <p class="text-xs text-muted">Putting a component in a system writes that system's membership, which needs <code>system:update</code>. Create it here, and someone holding that permission can add it to a system after.</p>
                  </Show>
                </div>
              }
            >
              <FieldRow label="System">
                <TreeSelect items={bindableSystemItems()} value={system()} onChange={setSystem} rootLabel="None" />
              </FieldRow>
            </Show>
            <FieldRow label="Location">
              <LocationSelect value={location()} onChange={setLocation} rootLabel="None" />
            </FieldRow>
          </div>
          <FieldRow label="Parent component" hint="Omit for a root component." read={[["components", components]]}>
            <TreeSelect items={componentItems()} value={parent()} onChange={setParent} rootLabel="Root (no parent)" />
          </FieldRow>
        </Show>
      </div>

      <CreateIdentity
        kind={props.kind}
        draft={() => labelDraft.data}
        pending={() => labelDraft.isFetching}
        nameRefused={() => unclassifiedSystem() || unnamedLocation() || nameRefused(labelDraft.error)}
        bucket={bucketText}
        namePen={namePen}
        displayPen={displayPen}
        namePlaceholder={placeholders().name}
        displayPlaceholder={placeholders().display}
        nameError={() => shown("name")}
        nameRef={focus.register("name")}
      />

      {/* Hidden submit button: FormActionBar's buttons are type=button, so without
          this the browser's implicit submission algorithm finds no submit target
          and Enter in a text field does nothing. */}
      <button type="submit" class="sr-only" tabindex={-1} />
      <FormActionBar actions={formActions} inline />
    </form>
  );
}
