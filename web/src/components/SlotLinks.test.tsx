import { describe, it, expect } from "vitest";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import RelationshipsPanel from "./RelationshipsPanel";
import SlotsPanel from "./SlotsPanel";
import { type EffectiveSlot } from "../lib/system_slots";
import { type Component as Comp } from "../lib/components";
import { type System } from "../lib/systems";
import { type Me } from "../lib/auth";
import { uuidFor } from "../lib/testids";
import { answerConfirms } from "../lib/confirm.testkit";
import { createRelationshipFilter } from "../lib/relationship_filter";
import { reply, serve } from "../testing/server";
import { typeInPicker } from "./ui/Picker.testkit";

// The slot's list and the system's Relationships tab read the same links
// (#4068). A link ended on the tab changes the list at once, where both are
// drawn, because the tab's writes read that same answer again.
const SYSTEM = uuidFor("briefing");
const PLATFORM = uuidFor("ucc-platform");
const system: System = { id: SYSTEM, name: "briefing", label: "Briefing", member_count: 0, actions: ["update"] };
const platform: Comp = { id: PLATFORM, name: "ucc-platform", label: "UCC Platform", product_id: uuidFor("p-ucc"), system_count: 0, actions: ["update", "link"] };
const slot: EffectiveSlot = {
  name: "meetings", label: "Meetings", quorum: 1, quorum_default: 1, accepted_types: [], pinned_products: [], holds: "components", accepted_standards: [],
  accepted_standard_ids: [], accepted_type_ids: [], pinned_product_ids: [], position_labels: [], route_instances: [], from_standard: false,
  assigned_to: [], positions: [], assigned: 0, understaffed: 1,
};
const link = {
  id: uuidFor("link"), type: "manages", by: "hand", upstream_kind: "component", upstream: "ucc-platform", upstream_label: "UCC Platform", upstream_id: PLATFORM,
  upstream_instance: "R1", upstream_verb: "manages", downstream_kind: "system", downstream: "briefing", downstream_label: "Briefing", downstream_id: SYSTEM,
  downstream_verb: "managed by", key: "ucc-room-id", value: "R1", comes_through: ["values", "commands"], presence: "live", created_at: "2026-12-01T00:00:00Z",
};
const admin: Me = { user: { id: "p", kind: "person" }, permissions: [">"], grants: [] };

describe("the slot's list and the system's links", () => {
  it("offers a service while it has a link, and greys it once the link is ended (#4068)", async () => {
    answerConfirms(true);
    let ended = false;
    const server = serve({
      "/auth/me": admin,
      "/systems": { systems: [system] },
      "/locations": { locations: [] },
      "/components": { components: [platform] },
      "/standards": { standards: [] },
      "/component-types": { component_types: [{ id: uuidFor("t-ucc"), name: "ucc-service", label: "UCC service" }] },
      "/products": { products: [{ id: uuidFor("p-ucc"), name: "ucc", label: "UCC", kind: "service", component_type_id: uuidFor("t-ucc") }] },
      "/systems/{name}/slots": { system: "briefing", slots: [slot] },
      "/systems/{name}/health": { owner_kind: "system", owner: "briefing", health: "healthy", members: [], transitions: [], systems: [], slots: [] },
      "/systems/{name}/relationships": () => ({ system: "briefing", relationships: ended ? [] : [link] }),
      "/components/{name}/unmatched": { component: "x", records: [] },
      "/views/fleet": { locations: [], systems: [] },
      "/components:health": { components: [] },
      "/approvals": { approvals: [] },
      "/components/{name}/reported/values": { component: "x", values: [], total: 0 },
      "/components/{name}/reported/events": { component: "x", events: [], more: false },
      "/components/{name}/reported/logs": { component: "x", logs: [], more: false },
      "DELETE /relationships/{id}": () => {
        ended = true;
        return reply(null, 204);
      },
    });
    const Page = () => {
      const filter = createRelationshipFilter("page", () => {});
      return (
        <>
          <SlotsPanel system={SYSTEM} canUpdate={true} />
          <RelationshipsPanel kind="system" id={SYSTEM} canUpdate={true} canDecide={true} host="page" filter={filter} />
        </>
      );
    };
    const q = render(() => <Page />);
    await server.settle();
    const picker = q.getByLabelText("Component to fill meetings");
    expect(await typeInPicker(picker, "")).toEqual(["UCC Platformucc-platform · no location"]);
    // Close the list, then end the link from the tab.
    fireEvent.keyDown(document.activeElement ?? document.body, { key: "Escape" });
    fireEvent.click(q.getByTestId(`relationship-${link.id}`));
    await screen.findByTestId("related-panel");
    fireEvent.click(screen.getByRole("button", { name: /^End/ }));
    await waitFor(() => expect(ended).toBe(true));
    await server.settle();
    await waitFor(async () => expect(await typeInPicker(picker, "")).toEqual(["UCC Platformucc-platform · no location · no link to this system"]));
  });
});
