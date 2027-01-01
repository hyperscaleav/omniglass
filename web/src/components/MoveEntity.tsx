import { Show, createMemo, createSignal, onCleanup } from "solid-js";
import { createFormSave } from "../lib/leave_guard";
import { createUnsure } from "../lib/changes";
import { NoAnswerError } from "../api/client";
import type { JSX } from "@solidjs/web";
import Button from "./Button";
import Picker, { type PickerOption } from "./ui/Picker";
import ListProblems, { type Listed } from "./ListProblems";
import SegmentedControl from "./ui/SegmentedControl";
import { moveComponent } from "../lib/components";
import { moveSystem, systemsQuery } from "../lib/systems";
import { innerSystemsQuery } from "../lib/member_systems";
import { applyMembershipSteps, componentSystems, planSystemMove, type Member } from "../lib/members";
import { componentSlots } from "../lib/child_slots";
import { systemSlots, systemSlotsQuery, staffingLabel } from "../lib/system_slots";
import { useRead } from "../lib/read";
import { awaiting, unconfirmed } from "../lib/unconfirmed";
import { entityLabel } from "../lib/entities";

// MoveEntity (#1804): "Move to...", the explicit relocation of a component or a
// system, on its edit face. It is its own act with its own button, not a field
// the face's Save carries: the API makes a move a separate, separately granted
// call (`<kind>:move`), so it runs the moment the operator confirms, and a
// refusal (a cycle, a destination outside their scope, a full slot, a taken
// name) reads in place under the picker where they chose, leaving the panel
// open to try another destination.
//
// What it moves, by mode:
//   place   the entity's location (`:move` with `location`)
//   parent  the entity's parent in its own tree (`:move` with `parent`): the
//           component tree for a component, the system tree for a system. The
//           server refuses a cycle; "No parent" makes it a root (an all-scoped
//           move grant)
//   system  (a component only) its system: join the destination, optionally
//           in a chosen slot, make it primary, and leave the one it was in.
//           Not a `:move` route: membership has its own verbs, so this runs
//           the planned membership steps (lib/members planSystemMove)
//
// The destination pickers are Picker lists whose option detail says where each
// choice is, so two rooms named alike are told apart by their place.
export type MoveKind = "component" | "system";
type Mode = "place" | "parent" | "system";

const ROOT = "\u0000root";

export default function MoveEntity(props: {
  kind: MoveKind;
  // The entity's uuid: the route's address, so a move that renames it changes
  // nothing the page holds.
  id: string;
  // Where it sits now, so the current choice reads as current and is not offered.
  currentPlace?: string;
  currentParent?: string;
  places: PickerOption[];
  parents: PickerOption[];
  // A component only: the systems it may be moved into, and what it is in now.
  systems?: PickerOption[];
  members?: Member[];
  // The system it is in that the person may not change, by name: a move to
  // another system would take it out, so it is off (#4485).
  kept?: string;
  // The reads behind each mode's choices, to name one that could not load.
  reads?: Partial<Record<Mode, readonly Listed[]>>;
  // Whether a move sent from here is still unanswered.
  onWaiting?: (waiting: boolean) => void;
  // Called after a move landed, to refresh what the page draws from. A move to
  // another system says what it did to the memberships.
  onMoved: (systems?: { to: string; from: string; left: string[] }) => void | Promise<void>;
  // Called after a move that may have stored only part (#4184): read again,
  // and keep what the person staged.
  // Given the system, when the move was to one: the person asked for it.
  onPartial: (system?: string) => void | Promise<void>;
}): JSX.Element {
  const [open, setOpen] = createSignal(false);
  const [mode, setMode] = createSignal<Mode>("place");
  const [dest, setDest] = createSignal<string | null>(null);
  const [slot, setSlot] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const [err, setErr] = createSignal<string | null>(null);
  const [done, setDone] = createSignal<string | null>(null);

  // Systems that did not load are not "no other system": the mode stays, to say so.
  const systemsLost = () => props.reads?.system?.some(([, read]) => read.data === undefined && !!read.error);
  const canSystem = () => props.kind === "component" && ((props.systems?.length ?? 0) > 0 || !!systemsLost());
  const modes = createMemo(() => [
    { value: "place", label: "Another location" },
    ...(canSystem() ? [{ value: "system", label: "Another system" }] : []),
    { value: "parent", label: props.kind === "component" ? "Under a component" : "Under a system" },
  ]);

  // What a half-done move still has to do (#4184): the systems to leave, and
  // what the component served before the first try, which stays. While it is
  // held, or a write has no answer the page has read past (#4439), the page may
  // be out of date, so no choice reads as current.
  const [owed, setOwed] = createSignal<{ leave: string[]; had: string[] } | undefined>(undefined);
  const stale = () => unconfirmed(props.id) || !!owed();
  const kept = () => (mode() === "system" ? props.kept : undefined);
  const fromSystem = () => props.members?.find((m) => m.primary)?.system_id ?? "";
  const options = createMemo<PickerOption[]>(() => {
    const m = mode();
    if (m === "place") {
      const list = props.places.map((o) => (o.value === props.currentPlace && !stale() ? { ...o, disabled: true, detail: o.detail ? `${o.detail} (current)` : "current" } : o));
      return props.currentPlace || stale() ? [{ value: ROOT, label: "No location", detail: "unplaces it" }, ...list] : list;
    }
    if (m === "system") return (props.systems ?? []).map((o) => (o.value === fromSystem() && !stale() ? { ...o, disabled: true, detail: o.detail ? `${o.detail} (current)` : "current" } : o));
    const list = props.parents.map((o) => (o.value === props.currentParent && !stale() ? { ...o, disabled: true, detail: o.detail ? `${o.detail} (current)` : "current" } : o));
    return props.currentParent || stale() ? [{ value: ROOT, label: "No parent (top level)", detail: "needs a grant over every location" }, ...list] : list;
  });

  // A system's inner systems stay where they are unless asked along (#4569).
  const movesSystem = () => open() && props.kind === "system" && mode() === "place";
  const systems = useRead(systemsQuery, () => movesSystem() && ([] as const));
  const inner = useRead(innerSystemsQuery, () => movesSystem() && !!systems.data && ([props.id, systems.data!] as const));
  const [along, setAlong] = createSignal(false);

  // The destination system's slots, for the optional slot choice.
  const slots = useRead(systemSlotsQuery, () => mode() === "system" && !!dest() && ([dest()!] as const));
  const slotOptions = createMemo<PickerOption[]>(() =>
    componentSlots(slots.data ?? []).map((s) => {
      const full = s.capacity != null && s.assigned >= s.capacity;
      return { value: s.name, label: entityLabel(s), detail: full ? `${staffingLabel(s)} (full)` : staffingLabel(s), disabled: full };
    }),
  );

  const reset = () => {
    setDest(null);
    setSlot(null);
    setAlong(false);
    setErr(null);
  };
  const pickMode = (m: string) => {
    setMode(m as Mode);
    reset();
  };
  const labelOf = (v: string) => {
    const hit = options().find((o) => o.value === v);
    return hit ? hit.label : v;
  };

  // Cancel forgets the try in flight along with what is owed.
  let tries = 0;
  const save = createFormSave();
  // A step with no answer leaves the memberships unknown until read again.
  const unsure = createUnsure();
  onCleanup(() => {
    void save.tell();
    // Nobody is left to see its own button spin.
    props.onWaiting?.(false);
  });
  const cancel = () => {
    save.tell();
    tries++;
    setOwed(undefined);
    props.onWaiting?.(false);
    setOpen(false);
    reset();
  };

  async function run() {
    const to = dest();
    if (to === null || busy() || kept()) return;
    setBusy(true);
    props.onWaiting?.(true);
    setErr(null);
    const mine = ++tries;
    const system = mode() === "system";
    const before = owed();
    let members = props.members ?? [];
    let primary = fromSystem();
    let had = before?.had ?? members.map((m) => m.system_id ?? "");
    let leave: string[] = [];
    let wrote = false;
    const where = to === ROOT ? (mode() === "place" ? "no location" : "the top level") : labelOf(to);
    let landed = 0;
    try {
      await save.run(async (step) => {
        const counted = async <T,>(write: Promise<T>) => {
          wrote = true;
          const done = await step(unsure.sent("move", awaiting(props.id, write)), "the move");
          landed++;
          return done;
        };
        if (system) {
          // After a try that stored part, or may have, the memberships are read
          // again first; a read that fails stops the move here.
          const settled = unsure.any() ? await unsure.settle(() => componentSystems(props.id)) : undefined;
          if (settled || before) {
            members = settled?.now ?? (await componentSystems(props.id));
            primary = members.find((m) => m.primary)?.system_id ?? "";
          }
          had = before?.had ?? members.map((m) => m.system_id ?? "");
          leave = (before?.leave ?? [primary]).filter((s) => s && s !== to);
          // The slots the component holds where it is leaving, read fresh: a
          // held slot refuses the leave, and a stale list would fail it halfway.
          const left: { system: string; slots: string[] }[] = [];
          for (const s of leave) {
            const slots = componentSlots(await systemSlots(s)).filter((x) => (x.assigned_to ?? []).length > 0 && heldBy(x, members));
            left.push({ system: s, slots: slots.map((x) => x.name) });
          }
          const [first, ...also] = left;
          const steps = planSystemMove({ members, to, from: first?.system ?? "", toSlot: slot() ?? undefined, fromSlots: first?.slots ?? [], also });
          const nameOf = (id: string) => {
            const option = props.systems?.find((o) => o.value === id);
            if (option) return option.label;
            const held = members.find((x) => x.system_id === id);
            return held ? entityLabel({ name: held.system, label: held.system_label }) : id;
          };
          await applyMembershipSteps(props.id, steps, counted, nameOf);
        } else {
          const body = mode() === "place" ? { location: to === ROOT ? "" : to } : { parent: to === ROOT ? "" : to };
          if (props.kind === "component") await counted(moveComponent(props.id, body));
          else {
            const also = mode() === "place" && along() ? (inner.data ?? []).filter((s) => s.id && s.movable) : [];
            await counted(moveSystem(props.id, body));
            for (const s of also) {
              try {
                await counted(moveSystem(s.id!, body));
              } catch (e) {
                const detail = (e as { detail?: unknown } | null)?.detail;
                // A lost answer is not a refusal, and keeps its own words.
                if (e instanceof NoAnswerError || typeof detail !== "string") throw e;
                throw { ...(e as object), detail: `${entityLabel(s)}: ${detail}` };
              }
            }
          }
        }
      });
      // A move that was cancelled says so in its own message, and leaves the
      // box opened since as it is.
      if (mine === tries) {
        setOwed(undefined);
        setDone(`Moved to ${where}.`);
        setOpen(false);
        reset();
      }
      await props.onMoved(system ? { to, from: primary, left: leave } : undefined);
    } catch (e) {
      // In place: the panel stays open under the choice the server refused.
      const why = save.why(e);
      if (mine === tries) setErr(why);
      // Part of it is stored, or may be: show what is.
      if (wrote && (landed || e instanceof NoAnswerError)) {
        if (mine === tries && system) {
          const left = before?.leave ?? [primary];
          setOwed({ leave: [...new Set([...left, ...(had.includes(to) ? [] : [to])])].filter(Boolean), had });
        }
        await props.onPartial(system ? to : undefined);
      }
    } finally {
      setBusy(false);
      props.onWaiting?.(false);
    }
  }

  return (
    <div class="flex flex-col gap-2" data-testid="move-entity">
      <Show
        when={open()}
        fallback={
          <span class="flex flex-wrap items-center gap-2">
            <Button size="sm" onClick={() => { setDone(null); reset(); setOpen(true); }}>Move to...</Button>
            <Show when={done()}>{(d) => <span role="status" class="text-xs text-muted">{d()}</span>}</Show>
          </span>
        }
      >
        <div class="flex flex-col gap-2 rounded-box border border-base-300 p-3">
          <span class="eyebrow">Move to...</span>
          <SegmentedControl label="Destination kind" options={modes()} value={mode()} onChange={pickMode} />
          <Picker
            aria-label="Destination"
            placeholder={mode() === "place" ? "Choose a location" : mode() === "system" ? "Choose a system" : props.kind === "component" ? "Choose a component" : "Choose a system"}
            options={options()}
            read={props.reads?.[mode()]}
            value={dest()}
            onChange={(v) => { setDest(v); setSlot(null); setErr(null); }}
          />
          <Show when={mode() === "place" && inner.data?.length ? inner.data : undefined}>
            {(list) => (
              <div class="flex flex-col gap-1 text-sm" data-testid="move-inner">
                <p class="text-muted">Systems inside it stay where they are: {list().map((s) => entityLabel(s)).join(", ")}.</p>
                <Show when={list().some((s) => s.movable)}>
                  <label class="flex items-center gap-2">
                    <input type="checkbox" class="checkbox checkbox-sm" checked={along()} onChange={(e) => setAlong(e.currentTarget.checked)} />
                    <span>{list().every((s) => s.movable) ? "Move them too" : `Move ${list().filter((s) => s.movable).map((s) => entityLabel(s)).join(", ")} too`}</span>
                  </label>
                </Show>
              </div>
            )}
          </Show>
          <Show when={mode() === "place"}>
            <ListProblems reads={[["systems inside it", inner]]} />
          </Show>
          <Show when={mode() === "system" && dest()}>
            <ListProblems reads={[["slots", slots]]} />
          </Show>
          <Show when={mode() === "system" && dest() && slotOptions().length > 0}>
            <Picker aria-label="Slot (optional)" placeholder="Slot (optional)" options={slotOptions()} value={slot()} onChange={setSlot} />
          </Show>
          <Show when={mode() === "system"}>
            <p class="text-xs text-muted">
              Joins the system, makes it this component's primary, and leaves the one it is in now. To keep both, use Also serves below.
            </p>
          </Show>
          <Show when={unconfirmed(props.id) && !busy()}>
            <p role="status" class="text-xs text-warning">Not yet checked what was saved.</p>
          </Show>
          <Show when={err()}>{(m) => <p role="alert" class="text-sm text-error">{m()}</p>}</Show>
          <span class="flex gap-2">
            <Button intent="action" size="sm" loading={busy()} disabled={dest() === null || !!kept()} title={kept() ? `Moving takes it out of ${kept()}, which needs system:update there.` : undefined} onClick={() => void run()}>Move</Button>
            <Button reads size="sm" onClick={cancel}>Cancel</Button>
          </span>
        </div>
      </Show>
    </div>
  );
}

// A slot's assigned_to lists component NAMES; the member rows carry this
// component's own name, which is how the slots this component holds are found.
function heldBy(s: { assigned_to: string[] | null }, members: Member[]): boolean {
  const mine = members[0]?.component;
  return !!mine && (s.assigned_to ?? []).includes(mine);
}
