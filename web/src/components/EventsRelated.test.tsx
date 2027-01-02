import { afterEach, describe, expect, it } from "vitest";
import EventsRelated from "./EventsRelated";
import { cleanup, render, screen } from "../testing/render";
import { serve } from "../testing/server";

afterEach(cleanup);

const at = "2026-12-31T10:00:00Z";
const link = { rule: "firmware", rule_id: "r-1", event_id: "3", event_type: "firmware-changed", message: "firmware 2.1 installed", received_at: at };
// The timeline's rows carry no links, so they are read from the owner's events.
const events = { events: [{ id: "7", ts: at, key: "link-down", message: "link down", related: [link] }, { id: "8", ts: at, key: "other", message: "not picked", related: [{ ...link, event_id: "4", message: "unpicked link" }] }] };

describe("what the picked events are related to", () => {
  for (const kind of ["components", "systems"] as const) {
    it(`reads it from the ${kind} events over the picked times alone`, async () => {
      const server = serve({ "/auth/me": { user: { id: "u-1", kind: "person" }, permissions: [">"], grants: [] }, "/components/{name}/events": events, "/systems/{name}/events": events });
      render(() => <EventsRelated kind={kind} id="x-1" rows={[{ id: 7, ts: at }]}>{(r) => <span>event {r.id}</span>}</EventsRelated>);
      await server.settle();
      expect((await screen.findByTestId("related")).textContent).toContain("firmware 2.1 installed");
      expect(screen.queryByText("unpicked link")).toBeNull();
      const call = server.callsTo("GET", `/${kind}/x-1/events`)[0]!;
      expect(JSON.stringify(call)).toContain("since");
    });
  }
});
