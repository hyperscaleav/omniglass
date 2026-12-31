import { For, Show, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";

import { useRead, revalidated } from "../lib/read";
import Button from "./Button";
import Eyebrow from "./Eyebrow";
import ListProblems, { noneWords, type Listed } from "./ListProblems";
import { UnmatchedPanel } from "./RelatedPanel";
import { Check, Plus, X } from "./icons";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { useMe } from "../lib/auth";
import { componentsQuery } from "../lib/components";
import { systemsQuery, type System } from "../lib/systems";
import { locationsQuery } from "../lib/locations";
import { componentWithAddress, distinctTexts, systemWithAddress } from "../lib/system_name";
import { endHref } from "../lib/relationships";
import { downstreamChoices, mayLink, relate as relateRecord, refusalWords, type DownstreamKind, type UnmatchedRecord } from "../lib/service_records";

// UnmatchedRecordPanel is the side panel of a record that is linked to nothing
// (#1389, #3633, #4036): what the component says of it, and Manage (or Schedule for
// a booking service's calendar), which links it. Only someone who may update the
// component sees unmatched records, since linking one is the only thing to do with
// them.

const capital = (s: string) => (s ? s[0]!.toUpperCase() + s.slice(1) : s);
// The action that links a record, in its type's own word: Manage, Schedule.
const matchVerb = (type: string) => capital(type.replace(/s$/, ""));

export default function UnmatchedRecordPanel(props: {
  component: string;
  record: UnmatchedRecord;
  // What its row reads by.
  title: string;
  icon?: JSX.Element;
  now: number;
  closing: boolean;
  onClose: () => void;
  // Reads again what a new link changes.
  onLinked: () => Promise<unknown>;
}): JSX.Element {
  const me = useMe();
  const u = () => props.record;
  const systems = useRead(systemsQuery);
  const components = useRead(componentsQuery);
  const locations = useRead(locationsQuery);
  const byId = <T extends { id: string }>(list: T[] | undefined) => new Map((list ?? []).map((x) => [x.id, x]));
  const systemById = createMemo(() => byId(systems.data));
  const componentById = createMemo(() => byId(components.data));
  const locationById = createMemo(() => byId(locations.data));
  const placeOf = (s: System) => (s.location_id ? locationById().get(s.location_id) : undefined);

  // Whether the caller may link a record to a candidate, by its own row's
  // actions; one whose row is not found cannot be chosen.
  const mayChoose = (c: { kind: string; id: string }) => {
    const hit = (c.kind === "system" ? systemById() : componentById()).get(c.id);
    return !!hit && mayLink(me.data, componentById().get(props.component), c.kind as DownstreamKind, hit.actions);
  };

  const choices = createMemo(() => {
    const { systems: s, components: c } = downstreamChoices(systems.data ?? [], components.data ?? [], props.component, me.data);
    return {
      systems: distinctTexts(s.map((x) => ({ id: x.id, name: x.name, text: systemWithAddress(x, placeOf(x)) }))),
      components: distinctTexts(c.map((x) => ({ id: x.id, name: x.name, text: componentWithAddress(x, systemById(), locationById()) })))
        .sort((a, b) => a.text.localeCompare(b.text, undefined, { numeric: true })),
    };
  });

  // The picker: whether it is open, what was picked, and the server's refusal when
  // it said no.
  const [picking, setPicking] = createSignal(false);
  const [picked, setPicked] = createSignal("");
  const [refusal, setRefusal] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);
  const openPicker = () => {
    setPicking(!picking());
    setPicked("");
    setRefusal(null);
  };

  async function relate(u: UnmatchedRecord, pick = picked()) {
    const [kind, downstream] = pick.split(":") as [DownstreamKind, string];
    if (!downstream) return;
    setBusy(true);
    setRefusal(null);
    try {
      await relateRecord(props.component, u, kind, downstream);
      setPicking(false);
      setPicked("");
      await props.onLinked();
    } catch (e) {
      setRefusal(refusalWords(e));
      // It went away since the picker filled: read the lists again, so the
      // picker stops offering it.
      if ((e as { status?: number } | null)?.status === 404) {
        setPicked("");
        void revalidated([systemsQuery.key, componentsQuery.key]);
      }
    } finally {
      setBusy(false);
    }
  }

  // The picker that links a record to what it is about. A booking service's calendar
  // is about a system, never a component.
  const relateForm = (u: () => UnmatchedRecord): JSX.Element => {
    const systemsOnly = () => u().relationship_type === "schedules";
    const lists = (): Listed[] => (systemsOnly() ? [["systems", systems]] : [["systems", systems], ["components", components]]);
    return (
      <div class="flex flex-col gap-1.5">
        <div class="flex flex-wrap items-center gap-1.5">
          <span class="text-xs text-muted">Its values land on</span>
          <select
            class="select select-bordered select-sm min-w-0 max-w-xs flex-1"
            aria-label={`What ${u().value} is about`}
            onChange={(e) => setPicked(e.currentTarget.value)}
          >
            <option value="">{noneWords(lists(), systemsOnly() ? "Pick a system…" : "Pick a system or component…")}</option>
            <Show when={choices().systems.length > 0}>
              <optgroup label="Systems">
                <For each={choices().systems}>{(s) => <option value={`system:${s.id}`}>{s.text}</option>}</For>
              </optgroup>
            </Show>
            <Show when={!systemsOnly() && choices().components.length > 0}>
              <optgroup label="Components">
                <For each={choices().components}>{(c) => <option value={`component:${c.id}`}>{c.text}</option>}</For>
              </optgroup>
            </Show>
          </select>
          <Button
            size="sm"
            intent="action"
            icon={Check}
            label={`${matchVerb(u().relationship_type)} ${u().value} as the one picked`}
            loading={busy()}
            disabled={!picked()}
            onClick={() => void relate(u())}
          >
            {matchVerb(u().relationship_type)}
          </Button>
          <Button reads square size="sm" icon={X} label="Cancel" title="Cancel" disabled={busy()} onClick={() => setPicking(false)} />
        </div>
        <ListProblems reads={lists()} />
        <Show when={refusal()}>
          {(r) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
        </Show>
      </div>
    );
  };

  return (
    <UnmatchedPanel
      record={u()}
      title={props.title}
      icon={props.icon}
      now={props.now}
      closing={props.closing}
      onClose={props.onClose}
      relate={
        <div class="flex flex-col gap-2">
          <Show when={(u().match?.outcome === "several" || u().match?.outcome === "matched") && (u().match?.candidates ?? []).length > 0}>
            <section data-testid="unmatched-candidates" class="flex flex-col gap-1.5">
              <Eyebrow
                label="Found by the match"
                hint="What the driver's match found for this record. It is pending in Approvals too, unless someone rejected it there."
              />
              <ul class="flex flex-col gap-1">
                <For each={u().match?.candidates ?? []}>
                  {(c) => (
                    <li class="flex items-center gap-2 text-xs">
                      <a href={withBase(endHref(c.kind, c.id))} class="link link-hover min-w-0 flex-1 truncate">{entityLabel(c)}</a>
                      <span class="text-faint">{c.kind}</span>
                      <Button
                        size="xs"
                        icon={Check}
                        label={`${matchVerb(u().relationship_type)} ${u().value} as ${entityLabel(c)}`}
                        loading={busy()}
                        disabled={!mayChoose(c)}
                        onClick={() => void relate(u(), `${c.kind}:${c.id}`)}
                      >
                        This one
                      </Button>
                    </li>
                  )}
                </For>
              </ul>
              {/* Found counts things the reader may not see and, past what the
                  match keeps, things it never named: either way, not listed. */}
              <Show when={(u().match?.found ?? 0) > (u().match?.candidates ?? []).length}>
                <span class="text-xs text-faint">and more not listed here</span>
              </Show>
              <Show when={!picking() && refusal()}>
                {(r) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{r()}</div>}
              </Show>
            </section>
          </Show>
          <div>
            <Button size="xs" icon={Plus} label={`${matchVerb(u().relationship_type)} ${u().value}`} expanded={picking()} onClick={openPicker}>
              {matchVerb(u().relationship_type)}
            </Button>
          </div>
          <Show when={picking()}>{relateForm(u)}</Show>
        </div>
      }
    />
  );
}
