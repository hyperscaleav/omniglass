import { For, Show, createEffect, createSignal, createUniqueId, onCleanup, untrack } from "solid-js";
import type { JSX } from "@solidjs/web";
import InfoTip from "./InfoTip";
import { Check, X } from "./icons";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import { caretOf, validateExpression, type ExpressionBinding, type ExpressionCheck, type ValidateExpression } from "../lib/expressions";
import { bindLabel, diagnosticHref, type Vocabulary } from "../lib/expressionEditor";
import type { ExpressionEditor } from "./expressionEditorView";
import { describeError } from "../lib/format";
import Tooltip from "./ui/Tooltip";

// ExpressionField is the console's one expression editor (#960, #1000): the
// source in a CodeMirror editor that reads Expr (highlighting), completes the
// site's bindings and builtins, shows a binding's doc on hover, and underlines
// each fault where it sits, all from one answer, POST /expressions:validate
// for the site, checked as it is typed (debounced). Beneath it each diagnostic
// is also pointed at under its line and column the way a compiler points, and
// the site's bindings and functions are listed, each with its doc a hover
// away. Everything it offers comes from the server's declaration of the site,
// so the field teaches exactly the language the engine runs, never a copy.
//
// It renders the editor FIRST and the rest beside it, so a FieldRow's label
// is the field's: a click on it focuses the editor, and the editor's content
// is named by that label (aria-labelledby; `label` names it where there is
// no FieldRow). Tab is left to move focus on, so the field never traps the
// keyboard. No native validation attributes (validation-guard): the check is
// the server's, and the caller learns the verdict through onCheck.
//
// A caller may offer starters (a calc rule's list functions, inserted at the
// cursor with the cursor left in the slot) and an action on a name nothing
// binds (onBind: a calc rule binds it by giving an input that alias), beside
// the fault and in its underline's tooltip.
export default function ExpressionField(p: {
  site: ValidateExpression["site"];
  // The sample key the expression reads (criteria types its value by it); the
  // field checks nothing until there is one.
  sampleKey: string;
  value: string;
  onInput: (v: string) => void;
  label: string;
  placeholder?: string;
  // How long typing must pause before a check (ms).
  debounce?: number;
  // For the calc site (#999): the rule's inputs and tier, which give the
  // expression its bindings (sampleKey is then the output key, which types the
  // result). The check names the tier as the routes do (tier, #3333).
  inputs?: { alias: string; key: string }[];
  tier?: "component" | "system";
  // What to say while there is no key to check against.
  needsKey?: string;
  // A site whose bindings no sample key types (action: an action rule's when
  // reads the alarm's fixed facts), so the field checks with no key at all.
  keyless?: boolean;
  // The verdict, so a form can refuse a source that does not compile: true
  // when it compiles, false when it does not (or is empty, has no key to be
  // checked against, could not be checked, or the editor did not load),
  // undefined while a check is pending.
  onCheck?: (ok: boolean | undefined) => void;
  // Starters, each inserted at the cursor, the cursor left
  // `cursor` characters in (label draws the slot).
  starters?: { label: string; text: string; cursor: number; title: string }[];
  // Bind a name the expression uses that nothing binds.
  onBind?: (name: string) => void;
  // Offer what can be added in the field itself, as it is clicked into or
  // tabbed into empty, and list nothing under it (#3759, #4590).
  offer?: boolean;
  // With offer, how much longer than a check a failed one waits to show, so
  // nothing turns red while someone is still typing (ms).
  settle?: number;
}): JSX.Element {
  const [check, setCheck] = createSignal<ExpressionCheck | null>(null);
  const [failed, setFailed] = createSignal<string | null>(null);
  // What the site lets the expression name (its bindings and builtins),
  // fetched apart from the source check, so completion has the site's words
  // from the first one on.
  const [vocab, setVocab] = createSignal<Vocabulary | null>(null);
  // The editor's chunk failed to load (a tab holding an old build's chunk
  // names): the field says so and is never ok.
  const [unloaded, setUnloaded] = createSignal(false);
  const verdict = (ok: boolean | undefined) => p.onCheck?.(unloaded() ? false : ok);
  const diagId = createUniqueId();
  let timer: ReturnType<typeof setTimeout> | undefined;
  let vocabTimer: ReturnType<typeof setTimeout> | undefined;
  let seq = 0;
  let vocabSeq = 0;
  let settling: ReturnType<typeof setTimeout> | undefined;
  // The source the current check answered, so its faults are placed in that
  // text and not in whatever has been typed since.
  let checked = "";

  const request = (source: string, key: string): ValidateExpression => {
    const body: ValidateExpression = { site: p.site, source };
    if (key) body.key = key;
    if (p.inputs) body.inputs = p.inputs.filter((i) => i.alias && i.key);
    if (p.tier) body.tier = p.tier;
    return body;
  };

  // The vocabulary depends on the site, the key and the calc inputs, never on
  // the source, so it is asked for (with an empty source) whenever those
  // change, on its own clock: typing, which holds the source check back
  // until a pause, never holds back the words the first one completes from.
  createEffect(
    () => [p.sampleKey, JSON.stringify(p.inputs ?? null), p.tier, p.site] as const,
    ([key]) => {
      clearTimeout(vocabTimer);
      const n = ++vocabSeq;
      if (!key && !p.keyless) {
        setVocab(null);
        return;
      }
      vocabTimer = setTimeout(async () => {
        try {
          const r = await validateExpression(request("", key));
          if (n === vocabSeq) setVocab({ bindings: r.bindings ?? [], builtins: r.builtins ?? [] });
        } catch {
          // Refused (a calc input the server no longer accepts, say): no
          // vocabulary, so nothing offers a name the engine has just refused.
          // The source check reports why.
          if (n === vocabSeq) setVocab(null);
        }
      }, p.debounce ?? 300);
    },
  );

  createEffect(
    () => [p.value, p.sampleKey, JSON.stringify(p.inputs ?? null), p.tier, p.site] as const,
    ([source, key]) => {
      clearTimeout(timer);
      clearTimeout(settling);
      const n = ++seq;
      // A fault on show is about text that has since changed.
      if (p.offer && untrack(check)?.ok === false) setCheck(null);
      if ((!key && !p.keyless) || !source.trim()) {
        setCheck(null);
        setFailed(null);
        verdict(false);
        return;
      }
      verdict(undefined);
      timer = setTimeout(async () => {
        try {
          const r = await validateExpression(request(source, key));
          if (n !== seq) return;
          const show = () => {
            setFailed(null);
            checked = source;
            setCheck(r);
            verdict(r.ok);
          };
          if (r.ok || !p.offer) {
            show();
            return;
          }
          setCheck(null);
          settling = setTimeout(show, p.settle ?? 900);
        } catch (e) {
          if (n !== seq) return;
          setCheck(null);
          // A keyless site's own route may be open to a caller the checker
          // is not (a subscription is notification:subscribe, the checker
          // rule:read): the field then says it could not check, and leaves the
          // verdict to the server, which judges the source when it is saved.
          if (p.keyless && (e as { status?: number } | null)?.status === 403) {
            setFailed("Not checked here: the server judges it when you save or test.");
            verdict(true);
            return;
          }
          setFailed(describeError(e));
          verdict(false);
        }
      }, p.debounce ?? 300);
    },
  );
  onCleanup(() => {
    clearTimeout(settling);
    clearTimeout(timer);
    clearTimeout(vocabTimer);
    // An answer in flight when the field goes is no one's: bumping the
    // sequences drops it, so it never reaches a form that has moved on.
    seq++;
    vocabSeq++;
  });

  // A condition that compiles and answers with something else: the server
  // refuses it in the compiler's words, which the second check says instead.
  const returns = () => (p.offer ? (check()?.diagnostics ?? []).map((d) => NOT_BOOL.exec(d.message)?.[1]).find(Boolean) : undefined);
  const diagnostics = () => (check()?.diagnostics ?? []).filter((d) => !(returns() && NOT_BOOL.test(d.message)));
  // Only an error refuses the source; a warning or a hint rides along with
  // one that compiles, so it never marks the field invalid.
  const refused = () => (check()?.diagnostics ?? []).some((d) => d.severity === "error");

  const host = (
    <div
      class={["textarea textarea-bordered min-h-0 w-full px-2 py-1.5 font-data text-sm leading-snug", { "textarea-error": refused() }]}
    />
  ) as HTMLDivElement;
  // A FieldRow's <label for> points at the host, which is not labelable:
  // the editor's content is named by that label (by id), and a click on it
  // focuses the editor by hand (as it did the textarea).
  let label: HTMLElement | null = null;
  const [labelId, setLabelId] = createSignal<string | undefined>(undefined);
  const aria = () => ({ label: p.label, labelledBy: labelId(), describedBy: diagId, invalid: refused() });
  const [editor, setEditor] = createSignal<ExpressionEditor | null>(null);
  let gone = false;
  const focusEditor = () => editor()?.focus();
  onCleanup(() => {
    gone = true;
    label?.removeEventListener("click", focusEditor);
    editor()?.destroy();
  });
  // CodeMirror is its own chunk, loaded the first time a field renders.
  import("./expressionEditorView")
    .then(({ mountExpressionEditor }) => {
      if (gone) return;
      label = host.id ? document.querySelector<HTMLElement>(`label[for="${host.id}"]`) : null;
      if (label) {
        if (!label.id) label.id = `${diagId}-label`;
        setLabelId(label.id);
      }
      setEditor(
        mountExpressionEditor(host, {
          doc: untrack(() => p.value),
          placeholder: untrack(() => p.placeholder ?? ""),
          aria: untrack(aria),
          vocab,
          onInput: (text) => {
            if (text !== p.value) p.onInput(text);
          },
          bindingCard,
          offers: () => !!p.offer,
        }),
      );
      label?.addEventListener("click", focusEditor);
    })
    .catch(() => {
      if (gone) return;
      setUnloaded(true);
      verdict(false);
    });

  // The form's value is the source of truth: a value set from outside (the
  // builder's expression, a reset) replaces the editor's.
  createEffect(() => [editor(), p.value] as const, ([ed, value]) => { ed?.setDoc(value); });
  createEffect(() => [editor(), aria()] as const, ([ed, label]) => { ed?.setAria(label); });
  createEffect(() => p.placeholder ?? "", (ph) => { editor()?.setPlaceholder(ph); }, { defer: true });
  // The words may land after the field already has the focus.
  createEffect(() => [editor(), vocab()] as const, ([ed, v]) => { if (v) ed?.offer(); });
  // Each answer's faults underlined in the source it answered.
  createEffect(() => [editor(), diagnostics()] as const, ([ed, ds]) => {
    ed?.setDiagnostics(checked, ds, p.onBind);
  });

  return (
    <>
      {host}
      <Show when={p.starters && p.starters.length > 0}>
        <div class="flex flex-wrap items-center gap-1" role="group" aria-label="Start from">
          <span class="text-[11px] text-faint">Start from</span>
          <For each={p.starters}>
            {(t) => (
              <Button reads
                intent="quiet"
                size="xs"
                class="font-data text-[12px] font-normal [font-variant-ligatures:none]"
                title={t.title}
                disabled={!editor()}
                onClick={() => editor()?.insert(t.text, t.cursor)}
              >
                {t.label}
              </Button>
            )}
          </For>
        </div>
      </Show>
      <div id={diagId} role="status" aria-live="polite" class="flex flex-col gap-1">
        <Show when={unloaded()}>
          <span class="text-[11px] text-error">The expression editor did not load; reload the page to edit this expression.</span>
        </Show>
        <Show when={!p.sampleKey && !p.keyless}>
          <span class="text-[11px] text-faint">{p.needsKey ?? "Choose what the rule reads to check this expression."}</span>
        </Show>
        <Show when={failed()}>{(m) => <span class="text-[11px] text-error">{m()}</span>}</Show>
        <Show when={p.offer && check()}>
          <ul aria-label="Checks" class="flex flex-col gap-0.5 text-[12px]" data-testid={check()!.ok ? "expression-ok" : "expression-checks"}>
            <Condition state={check()!.ok || returns() ? "passed" : "failed"}>{check()!.ok || returns() ? "It compiles" : "It does not compile"}</Condition>
            <Condition state={check()!.ok ? "passed" : returns() ? "failed" : "waiting"}>
              <Show when={returns()} fallback={check()!.ok ? "It returns true or false" : "It returns true or false, not checked yet"}>
                It does not return true or false. It returns {kindWord(returns()!)}: compare it with something, using == or {">"}.
              </Show>
            </Condition>
          </ul>
        </Show>
        <For each={diagnostics()}>
          {(d) => {
            const at = caretOf(checked, d.line, d.column);
            const source = checked;
            return (
              <div data-testid="expression-diagnostic" data-severity={d.severity} class="flex flex-col gap-0.5">
                <Show when={at}>
                  {(a) => (
                    <pre
                      tabindex="0"
                      role="region"
                      aria-label={`Line ${d.line} of the expression, with the fault marked`}
                      class="overflow-x-auto rounded bg-base-200 px-2 py-1 font-data text-[12px] leading-snug text-base-content/80 [font-variant-ligatures:none]"
                    >
                      {`${a().text}\n${a().caret}`}
                    </pre>
                  )}
                </Show>
                <span class={["flex flex-wrap items-baseline gap-x-2 text-[11px]", { [SEVERITY_TEXT[d.severity]]: true }]}>
                  <span>
                    <Show when={d.severity !== "error"}>
                      <span class="font-semibold">{SEVERITY_WORD[d.severity]}: </span>
                    </Show>
                    {d.line > 0 ? `Line ${d.line}, column ${d.column}: ` : ""}
                    {p.offer ? plainly(d.message) : d.message}
                  </span>
                  <Show when={d.code}>
                    <Tooltip as="a" class="link font-data text-[11px] text-muted" href={diagnosticHref(d.code!)} target="_blank" rel="noreferrer"
                      content="What this diagnostic catches, with examples">
                      {d.code}
                    </Tooltip>
                  </Show>
                  <Show when={d.unbound && p.onBind}>
                    <button type="button" class="link text-[11px] text-base-content/80" onClick={() => p.onBind!(d.unbound!)}>
                      {bindLabel(d.unbound!)}
                    </button>
                  </Show>
                  <Show when={d.fix}>
                    {(f) => (
                      <Button reads intent="quiet" size="xs" class="font-data text-[12px] font-normal" disabled={!editor() || p.value !== source} title={`Replace with ${f().replacement}`}
                        onClick={() => editor()?.applyFix(source, f())}>
                        {f().title}
                      </Button>
                    )}
                  </Show>
                </span>
              </div>
            );
          }}
        </For>
        <Show when={!p.offer && check()?.ok}>
          <span class="text-[11px] text-success" data-testid="expression-ok">Compiles; yields {check()!.result_type}.</span>
        </Show>
      </div>
      <Show when={!p.offer && vocab()}>
        {(c) => (
          <div class="flex flex-col gap-1.5 rounded border border-base-300 px-2 py-1.5">
            <Eyebrow
              label="It may name"
              hint="The bindings this expression can read, declared by the site and typed by what the rule reads. Ctrl-Space in the field offers them."
            />
            <div data-testid="expression-bindings" class="flex flex-wrap gap-1.5">
              <For each={c().bindings}>
                {(b) => (
                  <span class="inline-flex items-center gap-1">
                    <code class="font-data text-[12px]">{b.name}</code>
                    <span class="text-[11px] text-faint">{b.type}</span>
                    <Show when={b.doc}>
                      <InfoTip label={b.name} text={b.doc!} />
                    </Show>
                  </span>
                )}
              </For>
            </div>
            <Eyebrow label="Functions" hint="The builtins this site admits; any other function is refused when the rule is saved." />
            <div data-testid="expression-builtins" class="flex flex-wrap gap-x-2 gap-y-0.5 font-data text-[12px] text-base-content/70">
              <For each={c().builtins}>{(f) => <span>{f}</span>}</For>
            </div>
          </div>
        )}
      </Show>
    </>
  );
}

const NOT_BOOL = /^expected bool, but got (\S+)$/;
const kindWord = (got: string) => (got === "string" ? "text" : /^(u?int|float)/.test(got) ? "a number" : got);

// The compiler's words for the two mistakes a person makes most, which name
// its own tokens and types, said as what is wrong.
const plainly = (message: string) => {
  if (message === "unexpected token EOF") return "Something is missing at the end.";
  const field = / has no field (\S+)$/.exec(message);
  return field && message.startsWith("type ") ? `There is no field called ${field[1]}.` : message;
};

// One condition an expression has to meet, marked by shape and words as much
// as by colour.
function Condition(p: { state: "passed" | "failed" | "waiting"; children: JSX.Element }): JSX.Element {
  return (
    <li class={["flex items-start gap-1.5", { "text-success": p.state === "passed", "text-error": p.state === "failed", "text-faint": p.state === "waiting" }]}>
      <span aria-hidden="true" class="mt-0.5 flex h-3.5 w-3.5 flex-none items-center justify-center">
        <Show when={p.state !== "waiting"} fallback="–">
          <Show when={p.state === "passed"} fallback={<X size={13} />}>
            <Check size={13} />
          </Show>
        </Show>
      </span>
      <span>{p.children}</span>
    </li>
  );
}

// Each severity's color and word in the list beneath the field: an error
// says nothing more (it is the refusal), a warning and a hint name themselves.
const SEVERITY_TEXT: Record<string, string> = { error: "text-error", warning: "text-warning", hint: "text-info" };
const SEVERITY_WORD: Record<string, string> = { error: "Error", warning: "Warning", hint: "Hint" };

// The hover card for a binding: its name and type, and what it holds.
function bindingCard(b: ExpressionBinding): HTMLElement {
  return (
    <div class="flex max-w-xs flex-col gap-0.5 px-2 py-1.5">
      <span class="inline-flex items-baseline gap-1.5">
        <code class="font-data text-[12px]">{b.name}</code>
        <span class="text-[11px] text-faint">{b.type}</span>
      </span>
      {b.doc ? <span class="text-[12px] text-base-content/80">{b.doc}</span> : null}
    </div>
  ) as HTMLElement;
}
