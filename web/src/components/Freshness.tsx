import { Show, Switch, Match } from "solid-js";
import type { JSX } from "@solidjs/web";
import Tooltip from "./ui/Tooltip";
import { Clock } from "./icons";
import { ageShort, fmtTime, rel } from "../lib/format";

// How fresh a thing is, the same on every surface (#3633). A fresh one shows
// nothing, since a mark on every healthy row only hides the few that are not:
//
//   fresh    nothing (its time is on the hover of its name, LastReported)
//   late     an amber clock and a short age: "4m"
//   missing  amber words: "missing 4m"
//   never    grey words: "not reported yet"
//
// What counts as late is the surface's to decide: it knows how often the
// thing should report. A column whose header asks for the time shows the time.
export type FreshnessState = "fresh" | "late" | "missing" | "never";

const capital = (s: string) => s[0]!.toUpperCase() + s.slice(1);

// LastReported is when a thing was last heard of, for a tip: the age, then the
// moment. The word is the surface's own ("observed" for a value).
export function LastReported(p: { at: string; word?: string; now?: number }): JSX.Element {
  return (
    <>
      <span>Last {p.word ?? "reported"} {rel(p.at, p.now)}</span>
      <span class="text-muted tabular-nums">{fmtTime(p.at)}</span>
    </>
  );
}

export default function Freshness(p: {
  state: FreshnessState;
  // When it was last reported, and since when it has been missing.
  at?: string;
  since?: string;
  // Why it counts as late, in a sentence.
  why?: string;
  word?: string;
  now?: number;
  class?: string;
}): JSX.Element {
  const word = () => p.word ?? "reported";
  const words = () => (p.state === "missing" ? `missing${p.since ? ` ${ageShort(p.since, p.now)}` : ""}` : p.at ? ageShort(p.at, p.now) : "late");
  const spoken = () => {
    const last = p.at ? `${capital(`last ${word()}`)} ${rel(p.at, p.now)}.` : "";
    return [p.state === "missing" ? `${capital(words())}.` : "", last, p.why ?? ""].filter(Boolean).join(" ");
  };
  return (
    <Switch>
      <Match when={p.state === "late" || p.state === "missing"}>
        <Tooltip
          as="span"
          tabIndex={0}
          data-testid="freshness"
          aria-label={spoken()}
          class={`inline-flex items-baseline gap-1 whitespace-nowrap text-xs tabular-nums text-warning ${p.class ?? ""}`}
          content={
            (p.why || p.at) && (
              <span class="flex flex-col gap-0.5">
                <Show when={p.why}>{(why) => <span>{why()}</span>}</Show>
                <Show when={p.at}>{(at) => <LastReported at={at()} word={word()} now={p.now} />}</Show>
              </span>
            )
          }
        >
          <Show when={p.state === "late"}><span class="self-center"><Clock size={12} /></span></Show>
          {words()}
        </Tooltip>
      </Match>
      <Match when={p.state === "never"}>
        <span data-testid="freshness" class={`whitespace-nowrap text-xs text-faint ${p.class ?? ""}`}>not {word()} yet</span>
      </Match>
    </Switch>
  );
}
