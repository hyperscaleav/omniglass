import { describe, it, expect } from "vitest";
import { render } from "../testing/render";
import { serve, reply } from "../testing/server";
import { useRevokeSession } from "./sessions";

// Signing yourself out by revoking the session you are on, when no answer comes
// back: it may have worked, so the words do not say it failed (#4436).
describe("revoking your own current session", () => {
  async function revoke(current: boolean, answer: () => Response) {
    serve({ "POST /auth/me/sessions/{id}:revoke": answer });
    let ask!: ReturnType<typeof useRevokeSession>;
    render(() => {
      ask = useRevokeSession();
      return null;
    });
    return ask({ id: "s1", current });
  }
  const lost = () => {
    throw new TypeError("Failed to fetch");
  };

  it.each([true, false])("says no answer came back (current: %s)", async (current) => {
    const r = await revoke(current, lost);
    expect(r).toEqual({ ok: false, message: "The server could not be reached. This may or may not have been removed. Check before you try again." });
  });

  it("says it was not revoked when the server refuses", async () => {
    const r = await revoke(true, () => reply({ title: "Internal Server Error", detail: "the database is down" }, 500));
    expect(r).toEqual({ ok: false, message: "Could not revoke that session." });
  });
});
