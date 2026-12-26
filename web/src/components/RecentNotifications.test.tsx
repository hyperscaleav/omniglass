import { describe, expect, it } from "vitest";
import { render, screen } from "../testing/render";
import RecentNotifications from "./RecentNotifications";
import { type Notification } from "../lib/action_rules";
import { PILL_NEUTRAL } from "../lib/subscriptions";
import { serve } from "../testing/server";
import { uuidFor } from "../lib/testids";

// A blade's recent notifications (#1346) say how each delivery stands, in the
// one status pill the alarm timeline wears too (#1413). A notification an
// alarm's snooze suppressed (#1318) was deliberately not sent, so it reads
// "snoozed" in the neutral pill, never as a failure, and its reason is not a
// retry.

const at = "2026-10-29T04:00:00Z";
const base: Notification = {
  id: "00000000-0000-7000-8000-000000000001", alarm: "a-1", attempts: 0, channel: "webhook", component: "display-1", component_id: "c-1",
  created_at: at, notification_type: "alarm-raised", status: "suppressed", subject: "s", target: "ops-chat", text: "t", transition: "raised",
  action_rule: "page-ops",
};

async function mount(rows: Notification[]) {
  const server = serve({ "/notifications": { notifications: rows } });
  render(() => <RecentNotifications target="ops-chat" hint="h" />);
  await server.settle();
}

describe("RecentNotifications", () => {
  it("reads a notification a snooze suppressed as snoozed, in the shared neutral pill", async () => {
    await mount([{ ...base, last_error: "the alarm is snoozed until 2026-10-29 14:30 UTC by root" }]);
    const row = await screen.findByTestId("recent-notification");
    expect(row.getAttribute("data-status")).toBe("suppressed");
    const pill = row.querySelector("[data-testid=notification-status]") as HTMLElement;
    expect(pill, "no shared status pill").toBeTruthy();
    expect(pill.textContent).toBe("snoozed");
    expect(new Set(pill.className.split(/\s+/).filter(Boolean))).toEqual(new Set(PILL_NEUTRAL.split(" ")));
    expect(row.textContent).not.toContain("failed");
    expect(row.textContent).not.toContain("held back");
    const why = await screen.findByTestId("recent-notification-error");
    expect(why.textContent).toBe("the alarm is snoozed until 2026-10-29 14:30 UTC by root");
    expect(why.classList.contains("text-error")).toBe(false);
  });

  it("says a queued row's last error is being retried, and a failed row's as it stands", async () => {
    await mount([
      { ...base, id: "00000000-0000-7000-8000-000000000002", status: "queued", last_error: "the receiver answered 503" },
      { ...base, id: "00000000-0000-7000-8000-000000000003", status: "failed", last_error: "the receiver answered 503" },
    ]);
    const errs = await screen.findAllByTestId("recent-notification-error");
    expect(errs.map((e) => e.textContent)).toEqual(["Retrying: the receiver answered 503", "the receiver answered 503"]);
    const pills = Array.from(document.querySelectorAll("[data-testid=notification-status]")).map((p) => p.textContent);
    expect(pills).toEqual(["on its way", "failed"]);
  });
});

// A system's alarm has no component on the wire: the row carries system and
// system_id (#3989). With no id the reader cannot open it, so the name is plain
// text (ADR-3869).
describe("what a recent notification is about", () => {
  const system: Notification = { ...base, component: "", component_id: "", system: "hq-auditorium-1", system_id: uuidFor("hq-auditorium-1") };

  async function about(row: Notification) {
    await mount([row]);
    const el = await screen.findByTestId("recent-notification");
    return { el, links: Array.from(el.querySelectorAll("a")).map((a) => [a.textContent, a.getAttribute("href")]) };
  }

  it("names a system alarm's system and links to it", async () => {
    const { links } = await about(system);
    expect(links).toEqual([["hq-auditorium-1", `/systems/${uuidFor("hq-auditorium-1")}`]]);
  });

  it("names a component alarm's component and links to it", async () => {
    const { links } = await about({ ...base, component: "display-1", component_id: uuidFor("display-1") });
    expect(links).toEqual([["display-1", `/components/${uuidFor("display-1")}`]]);
  });

  it("names a system the reader may not open as plain text", async () => {
    const { el, links } = await about({ ...system, system_id: undefined });
    expect(el.textContent).toContain("hq-auditorium-1");
    expect(links).toEqual([]);
  });

  it("names a component the reader may not open as plain text", async () => {
    const { el, links } = await about({ ...base, component: "display-1", component_id: "" });
    expect(el.textContent).toContain("display-1");
    expect(links).toEqual([]);
  });
});
