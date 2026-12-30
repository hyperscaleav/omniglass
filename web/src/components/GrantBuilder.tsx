import { For, Show, createEffect, createMemo, createSignal, createUniqueId, onSettled } from "solid-js";
import { flattenTree, type TreeNode } from "../lib/treeselect";
import {
  chipStates,
  sameGrant,
  grantKey,
  validateStage,
  SCOPE_OPS,
  TREE_OP,
  type ChipState,
  type ExistingGrant,
  type GrantRef,
  type ScopeOp,
} from "../lib/grantdraft";
import { clicked, mergeStaged, nothingStaged, resettle, stageAdd, stageRemove, unstage, type Mark } from "../lib/staged";
import { createUnsure } from "../lib/changes";
import type { ScopeKind } from "../lib/users";
import { describeError } from "../lib/format";
import { Save, X } from "./icons";
import Button from "./Button";
import Tooltip from "./ui/Tooltip";
import { justSend, type Step } from "../lib/leave_guard";

// GrantBuilder is the filter-bar-style scope editor: a keyboard-staged combobox
// (role -> scope kind -> entity) builds a chip, and the whole set of changes is
// staged locally and applied only on Save (stage -> preview -> save, so there are
// no accidental or unclear grant edits). The staging semantics live in the pure
// staged and grantdraft cores; this is the input + chip UI over it, mirroring FilterBar's
// key -> op -> value language. I/O stays at the edge: roles, entity trees, and the
// save mutation are props, so the component tests without a server.
type ScopedKind = Exclude<ScopeKind, "all" | "group">;
const SCOPE_KINDS: ScopeKind[] = ["all", "location", "system", "component"];

// A role for the picker: the id it commits, the name and label it is shown by,
// and a title tooltip (the description + the permissions it grants), so an admin
// sees what a role confers while building a grant. The id is never shown.
export type RolePick = { id: string; name: string; label: string; title: string };

type Stage = "role" | "kind" | "entity" | "op";
type Suggestion =
  | { kind: "role"; value: string; name: string; label: string; title?: string; depth?: number }
  | { kind: "scope"; value: ScopeKind; label: string; depth?: number }
  | { kind: "entity"; value: string; label: string; depth: number; detail?: string }
  | { kind: "op"; value: ScopeOp; label: string; hint: string; depth?: number };

const errMsg = (e: "role-required" | "entity-required" | "duplicate"): string =>
  e === "duplicate" ? "That role is already granted at that scope." : e === "entity-required" ? "Pick an entity for that scope." : "Pick a role.";

// sent notes how one grant write ended: taken, refused or unanswered.
export type SentGrant = (change: Mark<GrantRef, ExistingGrant>, write: Promise<unknown>) => Promise<void>;

// SaveOrder is how a parent whose Save writes more than grants places the grant
// removals and additions among its own writes (#4385). `owner` says whether an
// owner grant is among them, which the server will not let meet a provider group.
// Each call sends all of its kind, or with `owners` only the owner grants (true)
// or only the rest (false).
export type SendGrants = (owners?: boolean) => Promise<void>;
export type SaveOrder = (owner: { added: boolean; removed: boolean }, removes: SendGrants, adds: SendGrants) => Promise<void>;

const removesFirst: SaveOrder = async (_owner, removes, adds) => {
  await removes();
  await adds();
};

export default function GrantBuilder(props: {
  userId: string;
  current: ExistingGrant[];
  roles: RolePick[];
  entities: (kind: ScopedKind) => TreeNode[];
  scopeName: (id: string) => string | undefined;
  canGrant: boolean;
  canRevoke: boolean;
  // Sends the changes, each write through sent, in the order it or its parent
  // chooses (#4385).
  onSave: (diff: { adds: GrantRef[]; removes: ExistingGrant[] }, step: Step, sent: SentGrant, order: SaveOrder) => Promise<void>;
  // Reads the grants from the server, and fails when it cannot.
  read: () => Promise<ExistingGrant[]>;
  // Reads the grants again, after a save and after a refused one.
  reread?: () => Promise<void>;
  // What to say when there are no grants: it differs for a user and a group.
  emptyText: string;
  // When present, the builder hides its own preview / Save row and hands its commit
  // (and revert, and dirty flag) up, so a parent (a detail blade's Save) drives the
  // grant commit as part of one edit session. `commit` rethrows on failure.
  bind?: (h: { commit: (step?: Step, order?: SaveOrder) => Promise<void>; cancel: () => void; dirty: () => boolean }) => void;
}) {
  // Only the changes are held here, never a copy of the stored grants, so reading
  // those again cannot clear them.
  const [staged, setStaged] = createSignal(nothingStaged<GrantRef, ExistingGrant>());
  const same = createMemo(() => sameGrant(props.roles));
  const merged = createMemo(() => mergeStaged(props.current, staged(), same()));
  const [stage, setStage] = createSignal<Stage>("role");
  const [pendRole, setPendRole] = createSignal("");
  const [pendKind, setPendKind] = createSignal<ScopedKind>("location");
  const [pendEntity, setPendEntity] = createSignal("");
  const [text, setText] = createSignal("");
  const [open, setOpen] = createSignal(false);
  const [sel, setSel] = createSignal(-1);
  const [err, setErr] = createSignal<string | null>(null);
  const [saving, setSaving] = createSignal(false);
  const listId = createUniqueId();
  let inputRef: HTMLInputElement | undefined;

  // Staged grants belong to one user. The memo keeps a re-read of that same user
  // from counting as a switch: an effect alone would fire on it.
  const user = createMemo(() => props.userId);
  createEffect(user, () => { resetAll(); }, { defer: true });

  const resetStaging = () => {
    setStage("role");
    setPendRole("");
    setPendKind("location");
    setPendEntity("");
    setText("");
    setSel(-1);
  };
  // Grant writes that got no answer (#4184).
  const unsure = createUnsure<Mark<GrantRef, ExistingGrant>>();
  const resetAll = () => {
    unsure.clear();
    setStaged(nothingStaged<GrantRef, ExistingGrant>());
    resetStaging();
    setErr(null);
  };

  const suggestions = createMemo<Suggestion[]>(() => {
    const t = text().trim().toLowerCase();
    if (stage() === "role") {
      return props.roles
        .filter((r) => r.name.toLowerCase().includes(t) || r.label.toLowerCase().includes(t))
        .map((r) => ({ kind: "role", value: r.id, name: r.name, label: r.label, title: r.title }) as Suggestion);
    }
    if (stage() === "kind") {
      return SCOPE_KINDS.filter((k) => k.includes(t)).map((k) => ({ kind: "scope", value: k, label: k }) as Suggestion);
    }
    if (stage() === "op") {
      return SCOPE_OPS.filter((o) => TREE_OP[o].label.toLowerCase().includes(t) || o.includes(t)).map(
        (o) => ({ kind: "op", value: o, label: `${TREE_OP[o].glyph}  ${TREE_OP[o].label}`, hint: TREE_OP[o].hint }) as Suggestion,
      );
    }
    const nodes = props.entities(pendKind());
    const byValue = new Map(nodes.map((n) => [n.value, n]));
    const tree = flattenTree(nodes);
    // An indented row already says what it is inside, so only what the indent
    // cannot say is added to it.
    if (!t) {
      return tree.map((o) => {
        const n = byValue.get(o.value);
        const detail = o.depth > 0 && n?.tell === n?.under ? undefined : n?.tell;
        return { kind: "entity", value: o.value, label: o.label, depth: o.depth, detail } as Suggestion;
      });
    }
    // A search drops rows, so an indent would point at a parent that may not be
    // there. Each match says what it is inside instead.
    return tree
      .filter((o) => o.label.toLowerCase().includes(t) || byValue.get(o.value)?.alias?.toLowerCase().includes(t))
      .map((o) => {
        const n = byValue.get(o.value);
        return { kind: "entity", value: o.value, label: o.label, depth: 0, detail: n?.tell || n?.under } as Suggestion;
      });
  });

  const commit = (role: string, kind: ScopeKind, scopeId?: string, op?: ScopeOp) => {
    const candidate: GrantRef = { role, scope_kind: kind, scope_id: scopeId, scope_op: op };
    const bad = validateStage([...merged().kept, ...merged().adds], candidate, same());
    if (bad) {
      setErr(errMsg(bad));
      return;
    }
    click(candidate, true);
    setStaged((s) => stageAdd(s, candidate, same()));
    setErr(null);
    resetStaging();
    inputRef?.focus();
  };

  const accept = (i: number) => {
    const s = suggestions()[i];
    if (!s) return;
    setErr(null);
    if (s.kind === "role") {
      setPendRole(s.value);
      setStage("kind");
      setText("");
      setSel(-1);
      inputRef?.focus();
      return;
    }
    if (s.kind === "scope") {
      if (s.value === "all") {
        commit(pendRole(), "all");
        return;
      }
      setPendKind(s.value as ScopedKind);
      setStage("entity");
      setText("");
      setSel(-1);
      inputRef?.focus();
      return;
    }
    if (s.kind === "entity") {
      // The operator applies to the chosen entity: advance to the op stage, where
      // subtree is pre-selected so Enter commits the common case immediately.
      setPendEntity(s.value);
      setStage("op");
      setText("");
      setSel(0);
      inputRef?.focus();
      return;
    }
    commit(pendRole(), pendKind(), pendEntity(), s.value);
  };

  // drop is a chip's X: a stored grant is marked for removal, a staged one is taken back.
  // A grant whose write got no answer remembers what was last asked of it.
  const click = (g: GrantRef, wants: boolean) => unsure.amend(clicked<GrantRef, ExistingGrant>(g, wants, same()));
  const drop = (c: ChipState) => {
    click(c.grant, false);
    setStaged((s) => (c.kind === "added" ? unstage(s, c.grant, same()) : stageRemove(s, c.grant as ExistingGrant, same())));
  };
  const restore = (g: GrantRef) => {
    click(g, true);
    setStaged((s) => unstage(s, g, same()));
  };

  // Backspace on an empty input steps back a stage, or removes the last chip when
  // already at the role stage (mirrors FilterBar's chip backspace).
  const stepBack = () => {
    if (stage() === "op") setStage("entity");
    else if (stage() === "entity") setStage("kind");
    else if (stage() === "kind") {
      setStage("role");
      setPendRole("");
    } else {
      const states = chipStates(props.current, merged());
      const last = states[states.length - 1];
      if (last && last.kind !== "removed") drop(last);
    }
  };

  const onKeyDown = (e: KeyboardEvent) => {
    const sugs = suggestions();
    if (e.key === "ArrowDown" && sugs.length) {
      e.preventDefault();
      setOpen(true);
      setSel((sel() + 1) % sugs.length);
    } else if (e.key === "ArrowUp" && sugs.length) {
      e.preventDefault();
      setSel((sel() - 1 + sugs.length) % sugs.length);
    } else if (e.key === "Enter") {
      e.preventDefault();
      accept(sel() >= 0 ? sel() : 0);
    } else if (e.key === "Tab" && sugs.length) {
      e.preventDefault();
      if (sugs.length === 1) accept(0);
      else {
        setOpen(true);
        setSel((sel() + (e.shiftKey ? -1 : 1) + sugs.length) % sugs.length);
      }
    } else if (e.key === "Escape") {
      resetStaging();
      setErr(null);
    } else if (e.key === "Backspace" && text() === "") {
      e.preventDefault();
      stepBack();
    }
  };

  const placeholder = () =>
    stage() === "role"
      ? "role…"
      : stage() === "kind"
        ? "scope: all, location, system, component"
        : stage() === "op"
          ? "match: at or under, under only, just this"
          : `${pendKind()}…`;

  // A staged grant holds the picked role's id; a saved one already holds its name.
  const roleName = (role: string): string => props.roles.find((r) => r.id === role)?.name ?? role;

  // A scoped chip shows the operator glyph so the scope is legible at a glance
  // (= just this, ≥ at or under, > under only); the all scope has no operator.
  const chipLabel = (g: GrantRef): string => {
    if (g.scope_kind === "all") return `${roleName(g.role)} @ all`;
    const name = (g.scope_id && props.scopeName(g.scope_id)) || g.scope_id;
    return `${roleName(g.role)} @ ${TREE_OP[g.scope_op ?? "subtree"].glyph} ${g.scope_kind}:${name}`;
  };

  const diff = createMemo(() => ({ adds: merged().adds, removes: merged().removes }));
  const dirty = createMemo(() => diff().adds.length > 0 || diff().removes.length > 0);

  // A staged change is let go once the server has taken it, so a refusal later
  // in the chain leaves only the rest to send (#4184). The grants are read again
  // either way: someone else may have given or taken one since.
  const send = async (step: Step = justSend, order: SaveOrder = removesFirst) => {
    const done: GrantRef[] = [];
    // What got no answer is read again first; a read that fails stops here.
    const got = unsure.any() ? await unsure.settle(() => props.read()) : undefined;
    let changes = diff();
    if (got) {
      // A stored grant names its role only. Where two roles share the name, the
      // page cannot tell which one is held, so it says so instead of giving one
      // back, or leaving one stored that was taken back.
      const named = (role: string) => props.roles.filter((r) => r.name === role);
      const byName = (g: GrantRef): GrantRef => ({ ...g, role: props.roles.find((r) => r.id === g.role)?.name ?? g.role });
      const untold = got.marks.filter((m) => {
        const item = byName(m.item);
        if (named(item.role).length < 2) return false;
        const key = grantKey(item);
        // Given back and not stored. Another role of the name picked from the
        // list does not say which one this was.
        if (m.op === "remove") return !!m.wants && !got.now.some((g) => g.id === m.item.id);
        // Taken back: one is stored, and not marked to go.
        return m.wants === false && got.now.some((g) => grantKey(g) === key && !staged().removes.some((r) => r.id === g.id));
      });
      const next = resettle(staged(), got.marks.filter((m) => !untold.includes(m)), got.now, same(), (g) => ({ role: named(g.role)[0]?.id ?? g.role, scope_kind: g.scope_kind, scope_id: g.scope_id, scope_op: g.scope_op }));
      setStaged(next);
      changes = mergeStaged(got.now, next, same());
      if (untold.length) {
        // The other unknown changes keep their places in what is staged.
        try {
          await props.reread?.();
        } catch {
          // The refusal below is what is told.
        }
        // Until the page shows what is stored, the next Save reads again.
        const ids = (list: ExistingGrant[]) => list.map((g) => g.id).sort().join();
        if (ids(props.current) !== ids(got.now)) unsure.keep(...untold);
        const { op, item } = untold[0];
        const role = byName(item).role;
        // In the shape of an API refusal, which is what the blades show.
        throw { detail: `Two roles are named ${role}, so this grant was not ${op === "remove" ? "given back. Add it again from the list." : "taken away. Remove it from the list."}` };
      }
    }
    try {
      await props.onSave(changes, step, async (change, write) => {
        await unsure.sent(change, write);
        done.push(change.item);
      }, order);
    } finally {
      // A read that fails must not keep what landed staged, or take the
      // place of the refusal.
      try {
        await props.reread?.();
      } catch {
        // The save's own end is what is told.
      }
      setStaged((s) => done.reduce((rest, g) => unstage(rest, g, same()), s));
    }
    resetAll();
  };

  // Bound mode: a parent blade's Save drives the commit. `commit` rethrows so the
  // blade can keep edit mode open and surface the error on failure.
  onSettled(() => props.bind?.({ commit: send, cancel: resetAll, dirty }));

  const save = async () => {
    setErr(null);
    setSaving(true);
    try {
      await send();
    } catch (e) {
      setErr(describeError(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <div inert={saving() ? true : undefined}>
      <div class="eyebrow mb-1.5">Role grants</div>
      {/* Chip row: existing grants (kept or marked for removal) then staged adds. */}
      <div class="flex flex-wrap items-center gap-1.5">
        <For each={chipStates(props.current, merged())} fallback={<span class="text-xs text-faint">{props.emptyText}</span>}>
          {(c) => (
            <Tooltip as="span" tabIndex={0}
              class={["inline-flex items-center gap-1 rounded-field border py-[3px] pl-2.5 pr-1 font-data text-[11px]", {
                "border-primary/40 bg-primary/10": c.kind === "unchanged",
                "border-success/50 bg-success/10 text-success": c.kind === "added",
                "border-base-300 bg-base-100 text-faint line-through": c.kind === "removed",
              }]}
              content={c.kind === "removed" ? "Marked for removal on save" : c.kind === "added" ? "New, applied on save" : undefined}
            >
              {chipLabel(c.grant)}
              <Show when={props.canRevoke || c.kind === "added"}>
                <Show
                  when={c.kind !== "removed"}
                  fallback={
                    <Button reads intent="bare" class="ml-px inline-flex text-faint no-underline hover:text-success" label={`Restore ${chipLabel(c.grant)}`} onClick={() => restore(c.grant)}>+</Button>
                  }
                >
                  <Button
                    reads={c.kind === "added"}
                    intent="bare"
                    class="ml-px inline-flex text-faint hover:text-error"
                    label={`${c.kind === "added" ? "Remove staged" : "Remove"} ${chipLabel(c.grant)}`}
                    onClick={() => drop(c)}
                  >
                    <X size={13} />
                  </Button>
                </Show>
              </Show>
            </Tooltip>
          )}
        </For>
      </div>

      {/* Staged combobox: role -> kind -> entity -> op, each commit a chip. */}
      <Show when={props.canGrant}>
        <div class="relative mt-2.5">
          <div
            class="flex flex-wrap items-center gap-1.5 rounded-field border border-base-300 bg-base-100 px-2 py-1"
            onClick={(e) => e.currentTarget === e.target && inputRef?.focus()}
          >
            <Show when={pendRole()}>
              <span class="font-data text-[11px] text-muted">
                {roleName(pendRole())} @
                {stage() === "entity" ? ` ${pendKind()}:` : stage() === "op" ? ` ${pendKind()}:${(pendEntity() && props.scopeName(pendEntity())) || pendEntity()} ` : ""}
              </span>
            </Show>
            <input
              ref={inputRef}
              type="text"
              class="min-w-[140px] flex-1 bg-transparent px-0.5 py-0.5 text-sm outline-none placeholder:text-faint"
              value={text()}
              placeholder={placeholder()}
              role="combobox"
              aria-label="Add a grant"
              aria-expanded={open() ? "true" : "false"}
              aria-controls={listId}
              aria-autocomplete="list"
              aria-activedescendant={sel() >= 0 ? `${listId}-opt-${sel()}` : undefined}
              onInput={(e) => {
                setText(e.currentTarget.value);
                setOpen(true);
                setSel(e.currentTarget.value.trim() ? 0 : -1);
              }}
              onFocus={() => setOpen(true)}
              onBlur={() => setTimeout(() => setOpen(false), 140)}
              onKeyDown={onKeyDown}
            />
          </div>
          <Show when={open() && suggestions().length > 0}>
            <ul id={listId} role="listbox" class="absolute z-40 mt-1.5 max-h-64 w-80 overflow-auto rounded-box border border-base-300 bg-base-100 p-1.5 shadow-2xl">
              <For each={suggestions()}>
                {(s, i) => (
                  <li>
                    <Tooltip
                      id={`${listId}-opt-${i()}`}
                      role="option"
                      aria-selected={sel() === i() ? "true" : "false"}
                      content={s.kind === "role" ? s.title : undefined}
                      class={["flex w-full items-center gap-2 rounded-field px-2 py-1.5 text-left text-sm", { "bg-primary/15": sel() === i(), "flex-wrap": s.kind === "entity", "tree-glyph": s.kind === "entity" && s.depth > 0 }]}
                      style={s.kind === "entity" ? { "padding-left": `${0.5 + s.depth}rem` } : undefined}
                      onMouseDown={(e) => {
                        e.preventDefault();
                        accept(i());
                      }}
                      onMouseEnter={() => setSel(i())}
                    >
                      <span class={{ "font-data": s.kind !== "scope" && s.kind !== "op" && s.kind !== "role" }}>{s.label}</span>
                      <Show when={s.kind === "entity" && s.detail}>
                        <span class="min-w-0 text-xs text-faint">{(s as { detail: string }).detail}</span>
                      </Show>
                      <Show when={s.kind === "role" && s.name.toLowerCase() !== s.label.toLowerCase()}>
                        <span class="font-data text-[11px] text-faint">{(s as { name: string }).name}</span>
                      </Show>
                      <Show when={stage() === "role"}>
                        <span aria-hidden="true" class="ml-auto text-xs text-faint">?</span>
                      </Show>
                      <Show when={s.kind === "op"}>
                        <span class="ml-auto pl-2 text-right text-[11px] text-faint">{(s as { hint: string }).hint}</span>
                      </Show>
                    </Tooltip>
                  </li>
                )}
              </For>
            </ul>
          </Show>
        </div>
      </Show>

      <Show when={err()}>
        <p class="mt-2 text-[11px] text-error">{err()}</p>
      </Show>

      {/* Preview + save: nothing is sent until the operator commits the diff. When
          bound to a blade's Save (props.bind), the blade owns this, so it hides. */}
      <Show when={dirty() && !props.bind}>
        <div class="mt-3 flex flex-wrap items-center gap-2 rounded-box border border-base-300 bg-base-100 px-3 py-2">
          <span class="text-xs text-base-content/70">
            Pending:
            <Show when={diff().adds.length}> <span class="font-medium text-success">+{diff().adds.length} to grant</span></Show>
            <Show when={diff().adds.length && diff().removes.length}>,</Show>
            <Show when={diff().removes.length}> <span class="font-medium text-error">-{diff().removes.length} to revoke</span></Show>
          </span>
          <span class="flex-1" />
          <Button reads size="xs" icon={X} onClick={resetAll} disabled={saving()}>Cancel</Button>
          <Button size="xs" intent="action" icon={Save} onClick={save} loading={saving()}>Save grants</Button>
        </div>
      </Show>
    </div>
  );
}
