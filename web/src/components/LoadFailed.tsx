import { describeError } from "../lib/format";

// LoadFailed stands where a list's rows or "none" line would, on a list that
// could not load (#4398).
export default function LoadFailed(props: { what: string; error: unknown }) {
  return (
    <div role="alert" class="alert alert-error alert-soft py-1.5 text-xs">
      <span>Could not load {props.what}: {describeError(props.error)}</span>
    </div>
  );
}
