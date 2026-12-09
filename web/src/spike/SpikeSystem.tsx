// A throwaway page for the #2595 spike: one system's health, slots and
// members, each a router liveQuery on the tab's one hub, with each read's
// connection status beside it.
import { Errored, For, Loading, createMemo } from "solid-js";
import { useParams } from "@solidjs/router";
import { healthRead, membersRead, slotsRead } from "./reads";

export default function SpikeSystem() {
  const params = useParams<{ name: string }>();
  const health = createMemo(() => healthRead(params.name));
  const slots = createMemo(() => slotsRead(params.name));
  const members = createMemo(() => membersRead(params.name));
  return (
    <main>
      <h1>{params.name}</h1>
      <Errored fallback={(err) => <p role="alert">Could not read: {String((err() as { detail?: string })?.detail ?? err())}</p>}>
        <Loading fallback={<p>Loading</p>}>
          <p>
            Health: <span data-testid="health">{health().health}</span>{" "}
            <small data-testid="health-status">{healthRead.status(params.name)}</small>
          </p>
          <p>
            Slots: <span data-testid="slots">{slots().length}</span>{" "}
            <small>{slotsRead.status(params.name)}</small>
          </p>
          <ul data-testid="members">
            <For each={members()}>{(m) => <li>{m.component}: {m.component_health}</li>}</For>
          </ul>
          <small>{membersRead.status(params.name)}</small>
        </Loading>
      </Errored>
    </main>
  );
}
