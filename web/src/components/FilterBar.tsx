import { For, Show, createEffect, createMemo, createSignal, createUniqueId } from "solid-js";
import type { JSX } from "@solidjs/web";
import { OP, opsFor, tokenToChip, chipGlyph, valueless, type FilterKey, type Chip, type OpKey } from "../lib/predicate";
import { Search, X } from "./icons";
import Button from "./Button";
import Tooltip from "./ui/Tooltip";

// FilterBar: the keyboard-driven chip search. A staged pipeline over one input:
// type a key, pick an operator, pick/enter a value; each commit is a chip. The
// matching/predicate logic lives in lib/predicate (tested); this is the input +
// suggestion UI. It is a bespoke combobox (the key->op->value staging does not
// map onto a standard listbox), with role/aria hand-set; Kobalte is used for the
// modal widgets (Drawer/CommandPalette) where it fits cleanly.
//
// The tag facets (FilterKey.presence) are not promoted to the top-level field
// list, which would crowd it and mix a field's match hint (substring/exact) with
// a field kind (tag). Instead one "tag" entry stands for all of them: picking it
// discloses the tag keys, and choosing a key rewrites the input to that key so the
// op/value stages proceed unchanged. Typing a tag key directly (environment:...)
// still works, so the guided path adds a step without removing the fast one.
//
// trailing flows the action rail into the same wrap row; bare drops the card
// chrome; clearable shows Clear at the line end when chips exist.
type Suggestion =
  | { kind: "key"; label: string; hint: string }
  | { kind: "op"; op: OpKey; glyph: string; label: string }
  | { kind: "value"; value: string; hint: string };

const GLYPH_RE = /^(!=|>=|<=|[~=≠^$>≥<≤])/;
// The synthetic field that groups the tag facets under one top-level entry.
const TAG_GROUP = "tag";
const isTag = <T,>(k: FilterKey<T>): boolean => k.presence === true;

export default function FilterBar<T>(props: {
  keys: FilterKey<T>[];
  rows: T[];
  chips: Chip[];
  onChips: (chips: Chip[]) => void;
  placeholder?: string;
  bare?: boolean;
  clearable?: boolean;
  trailing?: JSX.Element;
  // "n of m" while the chips narrow the list: shown beside the trailing rail,
  // absent when nothing filters (the sub-rail already carries the total).
  count?: { shown: number; total: number };
  // Live filtering (#2462): bare text typed with no key prefix narrows the rows
  // as it is typed, as a draft chip handed to onDraft (null when there is none).
  // Enter still commits it as a chip. Off, the text only counts on Enter.
  onDraft?: (draft: Chip | null) => void;
}) {
  const [text, setText] = createSignal("");
  const [open, setOpen] = createSignal(false);
  const [sel, setSel] = createSignal(-1);
  const listId = createUniqueId();
  let inputRef: HTMLInputElement | undefined;

  // The draft follows the text: bare words only, since "key:" is still being
  // staged into a chip and a half-typed key would match nothing.
  const fallbackKey = () => (props.keys.find((k) => k.hint === "substring") ?? props.keys[0])?.key ?? "";
  createEffect(
    () => {
      if (!props.onDraft) return undefined;
      const t = text();
      return t.trim() && !t.includes(":") ? tokenToChip(t, props.keys, fallbackKey()) : null;
    },
    (chip) => {
      if (chip !== undefined) props.onDraft?.(chip);
    },
  );
  const keyOf = (k: string) => props.keys.find((s) => s.key === k);

  const suggestions = createMemo<Suggestion[]>(() => {
    const t = text();
    const colon = t.indexOf(":");
    const tagKeys = props.keys.filter(isTag);
    if (colon < 0) {
      const frag = t.trim().toLowerCase();
      const sugs: Suggestion[] = props.keys
        .filter((k) => !isTag(k) && k.key.toLowerCase().includes(frag))
        .map((k) => ({ kind: "key", label: `${k.key}:`, hint: k.hint ?? "" }));
      // One "tag" entry stands in for every tag facet; selecting it lists the keys.
      if (tagKeys.length && TAG_GROUP.includes(frag)) sugs.push({ kind: "key", label: `${TAG_GROUP}:`, hint: "tag key" });
      return sugs;
    }
    const head = t.slice(0, colon);
    const rest = t.slice(colon + 1);
    // The tag group discloses its keys; each rewrites the input to that key, so
    // the following op/value stages are identical to any other field.
    if (head === TAG_GROUP) {
      const frag = rest.trim().toLowerCase();
      return tagKeys
        .filter((k) => k.key.toLowerCase().includes(frag))
        .map((k) => {
          const n = k.values ? k.values(props.rows).length : 0;
          return { kind: "key", label: `${k.key}:`, hint: n ? `${n} value${n > 1 ? "s" : ""}` : "" } as Suggestion;
        });
    }
    const spec = keyOf(head);
    if (!spec) return [];
    const m = rest.match(GLYPH_RE);
    const frag = (m ? rest.slice(m[0].length) : rest).trim().toLowerCase();
    const all = spec.values ? spec.values(props.rows) : [];
    // Match a value against its own label too (review finding 4,
    // task-15-review.md #4): a facet whose values are opaque (a uuid,
    // #627's own system_id) is otherwise unfindable by typing the name an
    // operator actually reads, since only the raw value was ever matched.
    const valSugs: Suggestion[] = all
      .filter((v) => v.toLowerCase().includes(frag) || (spec.valueLabel?.(v) ?? "").toLowerCase().includes(frag))
      .map((v) => ({ kind: "value", value: v, hint: spec.valueLabel ? spec.valueLabel(v) : "" }));
    if (m) return valSugs;
    const opSugs: Suggestion[] = opsFor(spec.type, spec.presence)
      .filter((op) => frag === "" || op.includes(frag) || OP[op].label.includes(frag))
      .map((op) => ({ kind: "op", op, glyph: OP[op].glyph, label: OP[op].label }));
    return [...opSugs, ...valSugs];
  });

  const reset = () => {
    setText("");
    setOpen(false);
    setSel(-1);
  };
  const commit = (raw: string) => {
    const c = tokenToChip(raw, props.keys, fallbackKey());
    if (c) props.onChips([...props.chips, c]);
    reset();
  };
  const accept = (i: number) => {
    const s = suggestions()[i];
    if (!s) return;
    const t = text();
    const colon = t.indexOf(":");
    if (s.kind === "key") {
      setText(s.label);
      setSel(-1);
      setOpen(true);
      inputRef?.focus();
      return;
    }
    const key = t.slice(0, colon);
    if (s.kind === "op") {
      // A value-less presence operator (exists / absent) has no value stage, so
      // selecting it commits the chip immediately.
      if (valueless(s.op)) {
        commit(`${key}:${OP[s.op].token}`);
        inputRef?.focus();
        return;
      }
      setText(`${key}:${OP[s.op].token}`);
      setSel(-1);
      setOpen(true);
      inputRef?.focus();
      return;
    }
    const rest = t.slice(colon + 1);
    const m = rest.match(GLYPH_RE);
    commit(`${key}:${m ? m[0] : ""}${s.value}`);
    inputRef?.focus();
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
      if (sel() >= 0 && sugs[sel()]) accept(sel());
      else if (text().trim()) commit(text());
    } else if (e.key === "Tab" && sugs.length) {
      e.preventDefault();
      if (sugs.length === 1) accept(0);
      else {
        setOpen(true);
        setSel((sel() + (e.shiftKey ? -1 : 1) + sugs.length) % sugs.length);
      }
    } else if (e.key === "Escape") {
      reset();
    } else if (e.key === "Backspace" && text() === "" && props.chips.length) {
      e.preventDefault();
      props.onChips(props.chips.slice(0, -1));
    }
  };
  const cycleOp = (i: number) => {
    const c = props.chips[i];
    const spec = keyOf(c.key);
    // Cycle only among operators of the same value-ness, so a value chip never
    // lands on a value-less operator (or the reverse) and end up mismatched.
    const list = opsFor(spec ? spec.type : "string", spec?.presence).filter((o) => valueless(o) === valueless(c.op));
    const next = list[(list.indexOf(c.op) + 1) % list.length];
    props.onChips(props.chips.map((x, j) => (j === i ? { ...x, op: next } : x)));
  };
  const reEdit = (i: number) => {
    const c = props.chips[i];
    props.onChips(props.chips.filter((_, j) => j !== i));
    setText(`${c.key}:${OP[c.op].token}${c.values[0] ?? ""}`);
    setOpen(true);
    inputRef?.focus();
  };

  return (
    <div
      class={props.bare ? "min-w-0 flex-[1_1_340px]" : "card border border-base-300 bg-base-200 px-2.5 py-2"}
      onClick={(e) => e.currentTarget === e.target && inputRef?.focus()}
    >
      <div class="flex min-h-8 flex-wrap items-center gap-1.5" data-testid="filter-row">
        <span class="mr-0.5 inline-flex text-faint"><Search size={15} /></span>
        <For each={props.chips}>
          {(c, i) => (
            <span class="inline-flex items-center gap-1 rounded-field border border-base-300 bg-base-100 py-[3px] pl-2.5 pr-1 text-xs">
              <span class="text-faint">{c.key}</span>
              <Tooltip class="font-data font-semibold text-primary" content="cycle operator" onClick={() => cycleOp(i())}>
                {chipGlyph(c.op)}
              </Tooltip>
              <Show when={c.values.length}>
                {/* The label, not the raw value (review finding 4,
                    task-15-review.md #4): a facet whose value is opaque (a
                    uuid, #627's own system_id) would otherwise paint that
                    uuid in the chip, which is exactly what this task exists
                    to stop showing operators. keyOf(c.key)?.valueLabel maps
                    it back to what an operator reads; a facet with no
                    valueLabel (the ordinary case, an already-readable
                    string) renders unchanged. c.values itself stays the raw
                    data the predicate matches on. */}
                <button class="font-data font-medium" onClick={() => reEdit(i())}>
                  {c.values.map((v) => keyOf(c.key)?.valueLabel?.(v) ?? v).join("|")}
                </button>
              </Show>
              <button class="ml-px inline-flex text-faint" aria-label="remove" onClick={() => props.onChips(props.chips.filter((_, j) => j !== i()))}>
                <X size={13} />
              </button>
            </span>
          )}
        </For>
        <div class="relative min-w-[120px] flex-1">
          <input
            ref={inputRef}
            type="text"
            // A filter is not a draft: closing over it loses nothing to ask about.
            data-draft="kept"
            class="w-full bg-transparent px-0.5 py-1 text-sm outline-none placeholder:text-faint"
            value={text()}
            placeholder={props.chips.length ? "" : (props.placeholder ?? "filter: key, operator, value")}
            role="combobox"
            aria-label={props.placeholder ?? "filter: key, operator, value"}
            aria-expanded={open() ? "true" : "false"}
            aria-controls={listId}
            aria-haspopup="listbox"
            aria-autocomplete="list"
            aria-activedescendant={sel() >= 0 ? `${listId}-opt-${sel()}` : undefined}
            onInput={(e) => {
              setText(e.currentTarget.value);
              setOpen(true);
              // Where a plain word is a search of its own (a `plain` key), no key
              // name is picked ahead of it: Enter searches, Tab completes.
              const v = e.currentTarget.value;
              const word = !v.includes(":") && props.keys.some((k) => k.plain);
              setSel(v.trim() && !word ? 0 : -1);
            }}
            onFocus={() => setOpen(true)}
            onBlur={() => setTimeout(() => setOpen(false), 140)}
            onKeyDown={onKeyDown}
          />
          <Show when={open() && suggestions().length > 0}>
            <ul id={listId} role="listbox" class="absolute z-40 mt-1.5 max-h-72 w-75 overflow-auto rounded-box border border-base-300 bg-base-100 p-1.5 shadow-2xl">
              <For each={suggestions()}>
                {(s, i) => (
                  <li>
                    <button
                      id={`${listId}-opt-${i()}`}
                      role="option"
                      aria-selected={sel() === i() ? "true" : "false"}
                      class={["flex w-full items-center justify-between gap-3 rounded-field px-2 py-1.5 text-left text-sm", { "bg-primary/15": sel() === i() }]}
                      onMouseDown={(e) => {
                        e.preventDefault();
                        accept(i());
                      }}
                      onMouseEnter={() => setSel(i())}
                    >
                      <span class={["inline-flex items-center gap-2", { "font-semibold": s.kind === "key" }]}>
                        <Show when={s.kind === "op"}>
                          <span class="w-4 text-center font-data text-primary">{(s as { glyph: string }).glyph}</span>
                        </Show>
                        {/* A value option leads with its label when one exists
                            (review finding 4, task-15-review.md #4: a facet whose
                            values are opaque, #627's own system_id, must not show
                            the uuid as the option an operator reads and picks by),
                            falling back to the raw value when there is none. */}
                        {s.kind === "value" ? (s.hint || s.value) : s.label}
                      </span>
                      <span class="text-xs text-faint">
                        {s.kind === "key" ? s.hint : s.kind === "op" ? "operator" : s.hint ? s.value : ""}
                      </span>
                    </button>
                  </li>
                )}
              </For>
            </ul>
          </Show>
        </div>
        <Show when={props.clearable && props.chips.length > 0}>
          <Button reads class="flex-none text-xs" onClick={() => props.onChips([])}>Clear</Button>
        </Show>
        <Show when={props.count && props.chips.length > 0 ? props.count : undefined}>
          {(c) => (
            <span data-testid="filter-count" class="ml-auto flex-none font-data tnum text-xs text-muted" aria-live="polite">
              {c().shown} of {c().total}
            </span>
          )}
        </Show>
        <Show when={props.trailing}>
          {/* Never wider than the row: a trailing rail that can wrap (a row of
              view controls) wraps inside the bar instead of running past the
              card's clipped edge on a narrow window. */}
          <div class={["flex max-w-full flex-none items-center gap-1.5", { "ml-auto": !(props.count && props.chips.length > 0) }]}>{props.trailing}</div>
        </Show>
      </div>
    </div>
  );
}
