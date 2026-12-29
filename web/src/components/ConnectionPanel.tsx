import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Drawer from "./Drawer";
import InfoTip from "./InfoTip";
import { ArrowUpRight, X } from "./icons";
import { withBase } from "../lib/base";
import { useFormActions } from "../lib/formactions";
import { portDown } from "../lib/dependencies";
import { joinedSentence } from "../lib/joined";
import { relationshipsHref } from "../lib/relationships";
import { Status } from "./RelationshipTree";
import type { ShownRow } from "../lib/relationship_tree";

// The side panel of a connection or a host link (#2428, #4036, #4165): how the two are
// joined, what the connection is and carries, what the switch says of the port, how the
// other one is, and the way to end it for someone who may. What each of those means is on
// its (i). What feeds this component and the reader may not open has a name and a port
// here, and no page to open.
export default function ConnectionPanel(props: { row: ShownRow; icon: JSX.Element; holding: boolean; endWord: string; onEnd?: () => void; refusal?: string | null; busy: boolean; now: number; closing: boolean; onClose: () => void }): JSX.Element {
  const r = () => props.row;
  const conn = () => r().conn;
  const port = () => conn()?.upstream_port;
  // The one whose port it is: the other when this page relies on it.
  const at = () => (r().relies ? r().label : "This component");
  const Fact = (p: { name: string; hint?: string; children: JSX.Element }): JSX.Element => (
    <><dt class="flex items-center gap-1 self-start text-faint">{p.name}<Show when={p.hint}>{(h) => <InfoTip text={h()} label={p.name} />}</Show></dt><dd class="flex min-w-0 flex-wrap items-center gap-2">{p.children}</dd></>
  );
  // A state that is wrong, in the words its row wears, with what it means beside it.
  const Mark = (p: { word: string; class: string; hint: string }): JSX.Element => (
    <span class="inline-flex items-center gap-1 text-faint"><span class={`badge badge-sm ${p.class}`}>{p.word}</span><InfoTip text={p.hint} label={p.word} /></span>
  );
  return (
    <Drawer
      open={!props.closing}
      onClose={props.onClose}
      title={<span class="flex min-w-0 items-center gap-2">{props.icon}<span class="truncate">{r().label}</span></span>}
      headerExtra={
        <Show when={r().other?.id}>
          {(id) => (
            <a class="link link-hover inline-flex items-center gap-1 text-sm" href={withBase(relationshipsHref("component", id()))} aria-label={`Open ${r().label}`} data-testid="related-open-page">
              Open page
              <ArrowUpRight size={14} />
            </a>
          )}
        </Show>
      }
    >
      <div data-testid="connection-panel" class="flex flex-col gap-4 text-sm">
        <Show when={props.onEnd}><Rail busy={props.busy} word={props.endWord} label={r().label} onEnd={() => props.onEnd!()} /></Show>
        <Show when={props.refusal}>{(why) => <div role="alert" class="rounded-box border border-error/40 bg-error/5 px-3 py-2 text-xs text-error">{why()}</div>}</Show>
        <dl class="grid grid-cols-[max-content_1fr] gap-x-4 gap-y-1.5 text-xs">
          <Fact name="Relationship" hint={r().hint?.(r().label)}>{joinedSentence(r(), r().label)}</Fact>
          <Show when={r().cable}><Fact name="Connection">{r().cable}</Fact></Show>
          <Show when={r().carries}><Fact name="Carries">{r().carries}</Fact></Show>
          <Show when={conn() && portDown(conn()!)}>
            <Fact name="Port">{port()}<Mark word="port down" class="badge-soft badge-error" hint={`${at()} reports it down: no link, and no PoE through it. Whatever is plugged into it is dark until the port comes back.`} /></Fact>
          </Show>
          <Show when={!!port() && conn()!.port_state === "unknown"}>
            <Fact name="Port">{port()}<Mark word="no link reported" class="badge-ghost" hint={`${at()} has not read its ports yet, or names them another way. Check the spelling against its Ports list, or a port that goes down will not be shown as a cause.`} /></Fact>
          </Show>
          <Show when={r().where}><Fact name="Location">{r().where}</Fact></Show>
          <Show when={r().health || props.holding}>
            <Fact name="Status">
              <Status row={r()} now={props.now} />
              <Show when={props.holding}><Mark word="holding this" class="badge-soft badge-error" hint="It does not answer, so checks on this component pause until it does." /></Show>
            </Fact>
          </Show>
        </dl>
      </div>
    </Drawer>
  );
}

// It draws nothing: it tells the Drawer what its button does.
function Rail(props: { busy: boolean; word: string; label: string; onEnd: () => void }): JSX.Element {
  useFormActions().bind({
    busy: () => props.busy,
    destructives: () => [{ label: props.word, ariaLabel: `${props.word} ${props.label}`, icon: X, onClick: () => props.onEnd() }],
  });
  return null;
}
