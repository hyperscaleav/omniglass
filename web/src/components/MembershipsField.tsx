import { isRefusal } from "../api/client";
import { For, Show, createMemo, createSignal } from "solid-js";
import LoadFailed from "./LoadFailed";
import ListProblems, { type Listed } from "./ListProblems";
import type { JSX } from "@solidjs/web";
import BladeField, { EMPTY_VALUE } from "./BladeField";
import Picker, { type PickerOption } from "./ui/Picker";
import { X } from "./icons";
import Button from "./Button";
import { entityLabel } from "../lib/entities";
import { bindableSystemNodes, memberOutcome, type Member } from "../lib/members";
import type { BladeEdit } from "../lib/blades";

// MembershipsField (#767, #1804): a component's systems, on the component's own
// edit face. The create form offers a System, which is the component's primary
// membership; an assignment an operator made there must be changeable from the
// surface that made it, so the edit face carries the same field.
//
// Three explicit controls, because the relation has three different acts and a
// single select hid which one a pick performed (choosing another system in it
// ADDED a membership and silently made it primary):
//   * "Also serves..." adds a system: the component is then in both
//   * "Primary system" chooses which of the memberships is the default; it
//     only lists systems the component is in or has just been staged into
//   * each chip's remove drops one membership
// Moving a component from one system to another is its own action, "Move to...",
// in the Placement section (MoveEntity), never a side effect of these.
//
// It stages drafts only; EntityForm's one Save turns them into the add /
// setPrimary / remove calls (lib/members planMembershipChanges), so a refusal
// surfaces in the form's own error line and leaves the face in edit.
//
// A system the reader may not open is named with no id (#3869). It is a plain
// chip: there is nothing to remove or make primary by, and Save leaves it.
//
// Read-only when `writable` is false (no system:update, or no system inside
// that scope): the memberships still read, and `why` says what to ask for.
export default function MembershipsField(props: {
  slot: BladeEdit;
  // Still being read, so the field cannot say what they are.
  reading?: boolean;
  // Why they could not be read, and how to ask again.
  lost?: unknown;
  onRetry?: () => void;
  // The component's memberships as the server has them.
  members: () => Member[];
  // Every system the caller can read, for labels and for the picker.
  systems: () => { id: string; name: string; label?: string; parent_id?: string | null; location_id?: string; actions?: string[] }[];
  // Where each system sits, for the picker's secondary text (tells two rooms
  // named alike apart); optional.
  placeOf?: (system: { id: string; location_id?: string }) => string | undefined;
  // The read behind `systems`, to name it when it could not load.
  systemLists?: readonly Listed[];
  writable: () => boolean;
  // Why the field is read-only, shown beneath it while editing.
  why: () => string | undefined;
  // The primary the operator chose; undefined until they touch it.
  primary: () => string | undefined;
  onPrimary: (systemID: string) => void;
  // Other memberships the operator has taken out, staged until Save.
  removed: () => ReadonlySet<string>;
  onRemove: (systemID: string) => void;
  // "Also serves...": systems staged to be added, until Save.
  added: () => ReadonlySet<string>;
  onAdd: (systemID: string) => void;
  onUnadd: (systemID: string) => void;
}): JSX.Element {
  const labelOf = (m: Member) => {
    const hit = m.system_id ? props.systems().find((s) => s.id === m.system_id) : undefined;
    return entityLabel(hit ?? { name: m.system, label: m.system_label });
  };
  const sysLabel = (id: string) => {
    const hit = props.systems().find((s) => s.id === id);
    return hit ? entityLabel(hit) : id;
  };

  // The memberships as Save will leave them: these are the chips and the only
  // choices for primary.
  const closed = createMemo(() => props.members().filter((m) => !m.system_id));
  const outcome = createMemo(() => memberOutcome(props.members(), { primary: props.primary(), removed: props.removed(), added: props.added() }));
  const chips = createMemo(() =>
    outcome().chips.map((c) => {
      const m = c.staged ? undefined : props.members().find((k) => k.system_id === c.id);
      return { ...c, label: m ? labelOf(m) : sysLabel(c.id) };
    }),
  );
  // The systems the person may change. One they may only see cannot be taken
  // off (#4485); whatever they did take off can always be put back.
  const changeable = createMemo(() => new Set(bindableSystemNodes(props.systems()).map((n) => n.id)));
  const locked = (c: { id: string; staged: boolean }) => !c.staged && !changeable().has(c.id);
  const primaryId = () => (chips().some((c) => c.id === outcome().primary) ? outcome().primary : "");
  // A system the reader may not open holds the role when the outcome says so.
  const closedPrimary = (m: Member) => outcome().primary === `closed:${m.system}`;
  // What "Also serves..." offers: the systems the caller may write that the
  // component is not already in (or staged into).
  const alsoOptions = createMemo<PickerOption[]>(() => {
    const here = new Set(chips().map((c) => c.id));
    const takenOff = props.members().flatMap((m) => (m.system_id && props.removed().has(m.system_id) ? [m.system_id] : []));
    return [...new Set([...changeable(), ...takenOff])]
      .filter((id) => !here.has(id))
      .map((id) => {
        const sys = props.systems().find((s) => s.id === id);
        return { value: id, label: sysLabel(id), detail: sys ? props.placeOf?.(sys) : undefined };
      });
  });

  // The picker adds and is done: it remounts after each pick so it reads empty
  // again instead of holding the text that was typed to find the system.
  const [pickN, setPickN] = createSignal(0);

  const read = (
    <Show
      when={props.members().length > 0}
      fallback={
        // Not read is not none (#4398).
        <Show when={!isRefusal(props.lost)} fallback={<span class="text-faint">Hidden from you</span>}>
          <Show when={props.lost} fallback={<span class="text-faint">{props.reading ? "Loading…" : EMPTY_VALUE}</span>}>
            <LoadFailed what="its systems" error={props.lost} onRetry={props.onRetry} />
          </Show>
        </Show>
      }
    >
      <span class="flex flex-wrap items-center gap-1.5">
        <For each={[...props.members()].sort((a, b) => Number(b.primary) - Number(a.primary))}>
          {(m) => (
            <span class="badge badge-sm gap-1">
              {labelOf(m)}
              <Show when={m.primary}><span class="text-faint">primary</span></Show>
            </span>
          )}
        </For>
      </span>
    </Show>
  );

  return (
    <BladeField
      label="Memberships"
      edit={props.slot}
      info="The systems this component serves. The primary is its default when no system is named; a shared component is in several. Also serves adds a system and keeps the others; Move to (under Placement) changes which system it is in. Changing them writes each system's membership, so it needs system:update."
      hint={props.slot.editing() ? props.why() : undefined}
      read={read}
      value={() => props.members().map((m) => m.system).join(", ")}
      children={
        props.slot.editing() ? (
          <>
          <Show when={props.writable() && !props.lost && !props.reading} fallback={read}>
            <div class="flex flex-col gap-2">
              <Show when={chips().length + closed().length > 0} fallback={<span class="text-xs text-muted">In no system.</span>}>
                <span class="flex flex-wrap items-center gap-1.5">
                  <For each={closed()}>
                    {(m) => (
                      <span class="badge badge-sm gap-1">
                        {labelOf(m)}
                        <Show when={closedPrimary(m)}><span class="text-faint">primary</span></Show>
                      </span>
                    )}
                  </For>
                  <For each={chips()}>
                    {(c) => (
                      <span class={["badge badge-sm gap-1", { "badge-outline": c.staged }]}>
                        {c.label}
                        <Show when={c.id === primaryId()}><span class="text-faint">primary</span></Show>
                        <Show when={c.staged}><span class="text-faint">new</span></Show>
                        <Show
                          when={!locked(c)}
                          fallback={
                            <Button intent="bare" class="cursor-not-allowed text-faint opacity-50" label={`Remove ${c.label}`} title="Taking it off needs system:update on this system." disabled>
                              <X size={12} />
                            </Button>
                          }
                        >
                          <button type="button" class="cursor-pointer" aria-label={`Remove ${c.label}`} onClick={() => (c.staged ? props.onUnadd(c.id) : props.onRemove(c.id))}>
                            <X size={12} />
                          </button>
                        </Show>
                      </span>
                    )}
                  </For>
                </span>
              </Show>
              <For each={[pickN()]}>
                {() => (
                  <Picker
                    aria-label="Also serves..."
                    placeholder="Also serves..."
                    options={alsoOptions()}
                    value={null}
                    onChange={(id) => {
                      if (!id) return;
                      props.onAdd(id);
                      setPickN((n) => n + 1);
                    }}
                  />
                )}
              </For>
              <Show when={chips().length > 1}>
                <label class="flex items-center gap-2 text-xs text-muted">
                  Primary system
                  <select
                    data-draft="kept"
                    class="select select-bordered select-sm"
                    value={primaryId()}
                    onChange={(e) => props.onPrimary(e.currentTarget.value)}
                  >
                    <Show when={closed().find(closedPrimary)}>
                      {(m) => <option value="" disabled selected>{labelOf(m())}</option>}
                    </Show>
                    <For each={chips()}>{(c) => <option value={c.id} selected={c.id === primaryId()}>{c.label}</option>}</For>
                  </select>
                </label>
              </Show>
            </div>
          </Show>
          <ListProblems reads={props.systemLists ?? []} />
          </>
        ) : undefined
      }
    />
  );
}
