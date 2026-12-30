import { Show } from "solid-js";
import type { JSX } from "@solidjs/web";
import Button from "./Button";

// DetailGate (#872): the states every detail view passes through before its
// body, in one place so the three kinds cannot drift. A miss is judged only
// once the reads are current (the create handoff lands on a new row's address
// while the cached view predates it), a read in flight holds the layout with
// a skeleton, and a failed read says why and offers Retry rather than a blank.
// The miss face is one message for "not there" and "not yours" (#4073): the
// server answers both the same way, so the words cover both.
export default function DetailGate(props: {
  noun: string;
  missing: boolean;
  pending: boolean;
  error: string | null;
  // The body has what it loaded before: a read that failed again keeps it,
  // with the error above (#4398).
  loaded?: boolean;
  retrying?: boolean;
  onRetry: () => void;
  ambiguous?: boolean;
  // What the ambiguous face lists beneath its message: the entities the name
  // could mean, each a link to its own page (#2858).
  candidates?: JSX.Element;
  children: JSX.Element;
}) {
  return (
    <Show
      when={!props.missing && !props.ambiguous}
      fallback={
        <div class="flex flex-col gap-2">
          <div role="alert" class="alert alert-warning alert-soft text-sm">
            <span>
              {props.ambiguous
                ? `More than one ${props.noun} has this name; ${props.candidates ? "pick the one you mean" : "open it from Explore"}.`
                : `You can't open this ${props.noun}. It may not exist, or you may not have access. If you think you should, ask an admin.`}
            </span>
          </div>
          <Show when={props.ambiguous && props.candidates}>{props.candidates}</Show>
        </div>
      }
    >
      <Show when={!props.pending} fallback={<div data-testid="detail-pending" class="skeleton h-32 w-full" />}>
        <Show
          when={!props.error || props.loaded}
          fallback={
            <div role="alert" class="alert alert-error alert-soft text-sm">
              <span class="flex-1">{props.error}</span>
              <Button reads size="xs" loading={props.retrying} onClick={() => props.onRetry()}>Retry</Button>
            </div>
          }
        >
          <Show when={props.error}>
            <div role="alert" class="alert alert-error alert-soft text-sm">
              <span class="flex-1">{props.error}</span>
              <Button reads size="xs" loading={props.retrying} onClick={() => props.onRetry()}>Retry</Button>
            </div>
          </Show>
          {props.children}
        </Show>
      </Show>
    </Show>
  );
}
