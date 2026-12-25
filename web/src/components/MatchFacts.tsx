import { For, Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import MatchedOn from "./MatchedOn";
import { withBase } from "../lib/base";
import { entityLabel } from "../lib/entities";
import { endHref } from "../lib/relationships";
import type { RecordMatch } from "../lib/service_records";

// The kind of proposal a finding waits in Approvals as.
const waitsAs = (m: RecordMatch) => (m.outcome === "several" ? "ambiguous_match" : m.outcome === "shared" ? "re_point" : m.differs_from_link ? "link_move" : "first_match");

// listed joins words as a list: "a", "a and b", "a, b and c".
const listed = (words: string[]) => (words.length < 2 ? words.join("") : `${words.slice(0, -1).join(", ")} and ${words.at(-1)}`);

// MatchFacts is what the driver's match looked up for a record and what came of
// it (#3760, #3889), a line for each fact, with a link to each thing the caller
// can read. approvals is the service whose Approvals the reader can open.
export default function MatchFacts(props: { match: RecordMatch; approvals?: string; class?: string }): JSX.Element {
  const m = () => props.match;
  const found = () => m().candidates ?? [];
  // The service's other records on the same thing: some by name, then how many
  // more there are and how many the reader cannot see.
  const others = () => {
    const names = m().also_on ?? [];
    const more = m().also_on_count - m().also_on_hidden - names.length;
    return listed([...names, ...(more > 0 ? [`${more} more`] : []), ...(m().also_on_hidden > 0 ? [`${m().also_on_hidden} you cannot see`] : [])]);
  };
  const things = () => (
    <For each={found()}>
      {(c, i) => <>{i() > 0 ? ", " : ""}<a href={withBase(endHref(c.kind, c.id))} class="font-medium hover:underline">{entityLabel(c)}</a></>}
    </For>
  );
  const facts = (): JSX.Element => {
    switch (m().outcome) {
      case "none":
        return "no match";
      case "no_field":
        return "not reported";
      case "several":
        // The server stops counting past 20, so the rest are said to be there, never counted.
        return <>{things()}{m().found > found().length ? " and more" : ""}</>;
      case "shared":
        return `also on ${others() || "another record"}`;
      case "disagrees":
        return found().length > 0 ? <>two values on {things()}</> : "two values";
      case "loop":
        return found().length > 0 ? <>{things()} manages this service</> : "manages this service";
      case "unlinked":
        return "link ended by a person";
      case "matched":
        // One that waits says so by its link to Approvals.
        return m().differs_from_link ? <>matches {found().length > 0 ? things() : "something you cannot see"}</> : null;
      default:
        return null;
    }
  };
  return (
    <Show when={m().matched_on.field}>
      <MatchedOn on={m().matched_on} class={props.class}>
        <Show when={facts()}>{(f) => <span class="text-muted">{f()}</span>}</Show>
        <Show when={m().rejected}>
          <span class="text-muted">rejected</span>
        </Show>
        <Show when={m().waiting && props.approvals}>
          {(id) => (
            <span>
              <a href={withBase(`/approvals?upstream=${encodeURIComponent(id())}&kind=${waitsAs(m())}`)} class="link link-hover" onClick={(e: MouseEvent) => e.stopPropagation()}>Approvals</a>
            </span>
          )}
        </Show>
      </MatchedOn>
    </Show>
  );
}
