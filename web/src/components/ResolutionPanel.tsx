import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { can, useMe } from "../lib/auth";
import { useRead } from "../lib/read";
import { componentSystemsQuery, type Member } from "../lib/members";
import { effectivePlacementQuery } from "../lib/placement";
import {
  bandLabel, byName, effectiveSecretsQuery, effectiveTagsQuery,
  effectiveVariablesQuery, mergeResolved, type ValueKind,
} from "../lib/resolution";
import LoadFailed from "./LoadFailed";

// ResolutionPanel shows a component's effective tags as the cascade actually
// produces them: the winning value, the tier it came from, and everything it beat.
// The flat pill list elsewhere answers "what is it"; this answers "why is it
// that", which is the only question an operator has when a value looks wrong.
//
// The selector is the point of this panel existing. The system band is seeded
// from MEMBERSHIP, so a component serving two rooms resolves differently for
// each, and until now there was no way to see that anywhere in the console. It
// appears only above one membership: a component in a single system, which is
// nearly all of them, sees exactly what it saw before and pays nothing for the
// shared case.
// KindChip names which cascade a row came from. The kinds are shown rather than
// split into sections because their bands genuinely differ, and one list makes
// that visible: a reader sees a secret resolving from a location next to a
// variable resolving from a system and can ask why.
function KindChip(props: { kind: ValueKind }): JSX.Element {
  const tone = () =>
    props.kind === "secret" ? "border-warning/40 text-warning" :
    props.kind === "variable" ? "border-info/40 text-info" :
    props.kind === "placement" ? "border-success/40 text-success" : "border-base-300 text-faint";
  return (
    <span class={`shrink-0 rounded border px-1 text-[9.5px] uppercase tracking-wide ${tone()}`}>
      {props.kind}
    </span>
  );
}

export default function ResolutionPanel(props: { component: string }): JSX.Element {
  const [forSystem, setForSystem] = createSignal("");
  const me = useMe();

  const memberships = useRead(componentSystemsQuery, () => [props.component] as const, { refetchOnFocus: false });
  const tags = useRead(effectiveTagsQuery, () => [props.component, forSystem()] as const, { refetchOnFocus: false });
  // Variables and secrets do not take a system: the variable cascade seeds its
  // system band from the PRIMARY membership and the secret cascade has no system
  // band at all, so neither reads again when the selector moves.
  const variables = useRead(effectiveVariablesQuery, () => [props.component] as const, { refetchOnFocus: false });
  // The viewer floor does not carry secret:read (#4376).
  const secrets = useRead(effectiveSecretsQuery, () => can(me.data, "secret", "read") && ([props.component] as const), { refetchOnFocus: false });
  // Which outpost collects it (#3514): a location or a component names one, the
  // nearest wins, and there is no system band.
  const placement = useRead(effectivePlacementQuery, () => [props.component] as const, { refetchOnFocus: false });

  // A value resolves only against a system the reader may open, so one named
  // with no id (#3869) is not offered.
  const systems = createMemo<Member[]>(() => (memberships.data ?? []).filter((m) => m.system_id));
  const shared = createMemo(() => systems().length > 1);
  const primary = createMemo(() => systems().find((m) => m.primary)?.system ?? "");
  const all = createMemo(() =>
    byName(mergeResolved(tags.data ?? [], variables.data ?? [], secrets.data ?? [], placement.data?.candidates ?? [])),
  );
  // A secret that wins from the platform band reaches every component whether
  // or not it binds one, so listing them buries what applies. They sit behind a
  // toggle, closed by default; tags and variables from the platform stay listed
  // (#2439).
  const isPlatformSecret = (g: { kind: ValueKind; winner?: { owner_kind: string } }) =>
    g.kind === "secret" && !["component", "system", "location"].includes(g.winner?.owner_kind ?? "platform");
  const [showPlatform, setShowPlatform] = createSignal(false);
  const platformCount = createMemo(() => all().filter(isPlatformSecret).length);
  // The first of the value reads that failed: with no values, this cannot say
  // none reach the component (#4398).
  const reads = [tags, variables, secrets, placement];
  const failed = () => reads.find((r) => r.error)?.error;
  const retry = () => reads.forEach((r) => r.error && r.refetch());
  // Until every read it sends has answered, it cannot say none reach it either.
  // The secrets read is never sent without secret:read, so it stays pending.
  const reading = () =>
    tags.isPending || variables.isPending || placement.isPending ||
    (secrets.isPending && (me.isPending || can(me.data, "secret", "read")));
  const groups = createMemo(() => (showPlatform() ? all() : all().filter((g) => !isPlatformSecret(g))));
  // The selector only governs the tag band, so it is offered only when a tag is
  // actually in play. Showing it above a list of variables would promise a
  // per-system answer the variable cascade does not give.
  const hasTags = createMemo(() => (tags.data ?? []).length > 0);

  return (
    <div class="flex flex-col gap-2">
      <div class="flex items-baseline justify-between gap-2">
        <span class="eyebrow">Effective values</span>
        <span class="shrink-0 text-[10.5px] text-faint">what won, and what it beat</span>
      </div>
      <p class="text-[11px] text-faint">
        A value here is not set on the component, it is the survivor of a cascade: platform, then location,
        then system, then the component itself, nearest wins. The kinds do not share the same rungs:
        a variable takes its system band from the primary membership, and a secret or the outpost that
        collects it has no system band at all, since a credential's owner, and where a device is read
        from, are never the system a component happens to serve.
      </p>

      <Show when={shared() && hasTags()}>
        <div class="flex flex-col gap-1 rounded-box border border-warning/40 bg-warning/5 px-3 py-2">
          <span class="text-[11px] text-base-content/70">
            This component serves {systems().length} systems and resolves differently for each.
          </span>
          <div class="flex items-center gap-2">
            <select
              class="select select-bordered select-xs min-w-0 flex-1"
              aria-label="Resolve against"
              value={forSystem()}
              onChange={(e) => setForSystem(e.currentTarget.value)}
            >
              <option value="">{primary() ? `${primary()} (its default)` : "its default"}</option>
              <For each={systems()}>
                {(m) => (
                  <Show when={m.system !== primary()}>
                    <option value={m.system}>{m.system}</option>
                  </Show>
                )}
              </For>
            </select>
          </div>
        </div>
      </Show>

      <Show when={platformCount() > 0}>
        <button
          type="button"
          data-testid="platform-values-toggle"
          class="self-start text-[11px] text-muted underline decoration-dotted hover:text-base-content"
          aria-expanded={showPlatform() ? "true" : "false"}
          onClick={() => setShowPlatform((v) => !v)}
        >
          {showPlatform() ? "Hide" : "Show"} platform values ({platformCount()})
        </button>
      </Show>

      <Show when={failed()}>
        <LoadFailed what="every value" error={failed()} retrying={reads.some((r) => r.isFetching)} onRetry={retry} />
      </Show>

      <Show
        when={groups().length}
        fallback={
          <Show when={!failed()}>
            <p class="rounded-box border border-dashed border-base-300 px-3 py-3 text-center text-[12px] text-faint">
              {reading() ? "Loading…" : platformCount() > 0 ? "Only platform values apply." : can(me.data, "secret", "read") ? "No values reach this component." : "No values you can see reach this component."}
            </p>
          </Show>
        }
      >
        <div class="divide-y divide-base-300 overflow-hidden rounded-box border border-base-300">
          <For each={groups()}>
            {(g) => (
              <div class="flex flex-col gap-1 px-3 py-2">
                <div class="flex items-baseline gap-2">
                  <KindChip kind={g.kind} />
                  <span class="min-w-0 flex-1 truncate font-mono text-[12px]">{g.name}</span>
                  {/* A secret carries no value here: its fields are masked and the
                      answer worth having is WHICH secret applies, not what is in
                      it. Reveal is audited and lives on the Secrets page. */}
                  <span class="font-mono text-[12px]">
                    {g.kind === "secret" ? <span class="text-faint">masked</span> : (g.winner?.value ?? "—")}
                  </span>
                </div>
                <Show when={g.winner}>
                  <span class="text-[10.5px] text-faint">
                    from {bandLabel(g.winner!.owner_kind)}
                    {g.winner!.owner_name ? ` ${g.winner!.owner_name}` : ""}
                  </span>
                </Show>
                {/* What it beat. Shown rather than hidden, because a value that
                    looks wrong is usually a value that won from the wrong tier. */}
                <Show when={g.shadowed.length}>
                  <div class="flex flex-col gap-0.5 border-l border-base-300 pl-2">
                    <For each={g.shadowed}>
                      {(s) => (
                        <span class="text-[10.5px] text-faint line-through decoration-base-content/25">
                          {s.kind === "secret" ? "" : `${s.value} `}from {bandLabel(s.owner_kind)}
                          {s.owner_name ? ` ${s.owner_name}` : ""}
                        </span>
                      )}
                    </For>
                  </div>
                </Show>
              </div>
            )}
          </For>
        </div>
      </Show>
    </div>
  );
}
