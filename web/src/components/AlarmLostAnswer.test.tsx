import { describe, it, expect, vi, afterEach } from "vitest";
import { render, fireEvent, screen, waitFor } from "../testing/render";
import { reply, serve } from "../testing/server";
import { type Me } from "../lib/auth";
import AcknowledgeButton from "./AcknowledgeButton";
import SnoozeButton from "./SnoozeButton";

// #4212: an alarm control whose write got no answer does not say it failed,
// since the server may have done it.
const operator: Me = { user: { id: "p", kind: "person" }, permissions: ["alarm:acknowledge", "alarm:snooze"], grants: [] };
const lost = () => Promise.reject(new TypeError("Failed to fetch"));

describe("alarm controls, with no answer from the server", () => {
  afterEach(() => vi.restoreAllMocks());

  async function press(name: RegExp, control: () => ReturnType<typeof AcknowledgeButton>, route: string, answer: () => unknown = lost) {
    const server = serve({ "/auth/me": operator, [route]: answer });
    render(control);
    await server.settle();
    fireEvent.click(screen.getByRole("button", { name }));
    return await waitFor(() => screen.getByRole("alert"));
  }

  it("Acknowledge says it may have worked", async () => {
    const alert = await press(/Acknowledge/, () => <AcknowledgeButton componentId="disp-1" alarm={{ id: "a-1" }} />, "POST /components/{name}/alarms/{id}:acknowledge");
    expect(alert.textContent).toBe("No answer. It may have worked.Retry");
  });

  it("Unsnooze says it may have worked", async () => {
    const alert = await press(/Unsnooze/, () => <SnoozeButton componentId="disp-1" alarm={{ id: "a-2", snoozed_until: "2030-01-01T00:00:00Z" }} surface="x" />, "POST /components/{name}/alarms/{id}:unsnooze");
    expect(alert.textContent).toBe("No answer. It may have worked.Retry");
  });

  it("still says it could not when the server refused", async () => {
    const alert = await press(/Acknowledge/, () => <AcknowledgeButton componentId="disp-1" alarm={{ id: "a-3" }} />, "POST /components/{name}/alarms/{id}:acknowledge", () => reply({ title: "Conflict", status: 409, detail: "already cleared" }, 409));
    expect(alert.textContent).toBe("Could not acknowledge.Retry");
  });
});
