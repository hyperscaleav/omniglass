import { describe, it, expect, vi, afterEach } from "vitest";
import { useChangePassword, useUpdateProfile, setMyAvatar, removeMyAvatar } from "./auth";
import { useRevokeAllSelfSessions, useRevokeAllUserSessions, useRevokeSession, useRevokeUserSession } from "./sessions";
import { usePatchNamespace, useRestoreAllDefaults, useRestoreNamespace } from "./settings";
import { startSelfLink, useLinkIdentity, useUnlinkIdentity, useUnlinkSelf } from "./identityLinks";
import { answerConsent } from "./oauth";
import { impersonate } from "./impersonation";

// #4212: each of these answers { ok: false, message } and its page shows the
// message. With no answer from the server they threw instead, so the page said
// nothing and its button kept spinning.
const writes: [string, () => Promise<unknown>][] = [
  ["save the profile", () => useUpdateProfile()({ label: "x" })],
  ["change the password", () => useChangePassword()("old", "new-password")],
  ["set the picture", () => setMyAvatar(new File(["x"], "me.png"))],
  ["remove the picture", () => removeMyAvatar()],
  ["revoke a session", () => useRevokeSession()({ id: "s", current: false })],
  ["revoke my sessions", () => useRevokeAllSelfSessions()("session")],
  ["revoke a person's session", () => useRevokeUserSession("u")("s")],
  ["revoke a person's tokens", () => useRevokeAllUserSessions("u")("token")],
  ["save a setting", () => usePatchNamespace()("ui", { theme: "x" })],
  ["restore a namespace", () => useRestoreNamespace()("ui")],
  ["restore every default", () => useRestoreAllDefaults()()],
  ["link an identity", () => useLinkIdentity("u")("iss|sub")],
  ["unlink an identity", () => useUnlinkIdentity("u")("l")],
  ["start linking", () => startSelfLink("password")],
  ["unlink my identity", () => useUnlinkSelf()("l", "password")],
  ["answer a consent", () => answerConsent({ client_id: "c" } as never, true, [])],
  ["start View as", () => impersonate("u", "Sam", "view_as")],
];

describe("a write that answers ok or a message, with no answer from the server", () => {
  afterEach(() => vi.unstubAllGlobals());

  it.each(writes)("%s: says so, with care", async (_, write) => {
    vi.stubGlobal("fetch", vi.fn(async () => Promise.reject(new TypeError("Failed to fetch"))));
    await expect(write()).resolves.toMatchObject({ ok: false, message: expect.stringMatching(/^The server could not be reached\. This may or may not have been (saved|deleted)\./) });
  });
});
