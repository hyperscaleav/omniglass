import { Show, For, createSignal, createEffect } from "solid-js";
import { changedFields, hasChanges } from "../lib/changes";
import type { JSX } from "@solidjs/web";

import InfoTip from "../components/InfoTip";
import PasswordField from "../components/PasswordField";
import Button from "../components/Button";
import Drawer from "../components/Drawer";
import KVStacked from "../components/KVStacked";
import Collapsible from "../components/ui/Collapsible";
import FieldRow from "../components/FieldRow";
import { useFormActions } from "../lib/formactions";
import SessionsList from "../components/SessionsList";
import SelfIdentityLinks from "../components/SelfIdentityLinks";
import { passwordError, isPasswordPolicyMessage, tokenTtlError } from "../lib/validate";
import { can, canFleet, useMe, useUpdateProfile, useChangePassword, setMyAvatar, removeMyAvatar, myAvatarQuery } from "../lib/auth";
import { useSessions, useRevokeSession, useRevokeAllSelfSessions, createSelfToken, type Session } from "../lib/sessions";
import { Bell, Check, Copy, Key, LogOut, Plus, Save, Trash } from "../components/icons";
import { kindLabel, myGroupsQuery } from "../lib/users";
import { scopeWords, permissionLabel } from "../lib/access";
import { revalidate } from "@solidjs/router";
import { useRead } from "../lib/read";
import { confirmAction } from "../lib/confirm";
import Tooltip from "../components/ui/Tooltip";
import { withBase } from "../lib/base";
import { createFormSave } from "../lib/leave_guard";
import { describeError } from "../lib/format";
import { toast } from "../lib/toast";

// Profile is the signed-in operator's own account surface: edit your label
// and email, change your password, and (pedagogically) see the identity model you
// operate under, your user, its permissions, and its role grants. Every field
// here is self-scoped; the server edits only the caller's own user.
// One row of the Access card: the label on the left, its value on the right.
function AccessRow(p: { label: string; value: JSX.Element }) {
  return (
    <div class="flex items-baseline gap-4 px-3 py-2">
      <dt class="eyebrow w-20 shrink-0">{p.label}</dt>
      <dd class="min-w-0 flex-1 text-sm">{p.value}</dd>
    </div>
  );
}

export default function Profile() {
  const me = useMe();
  // The caller's own groups, read from their user record. The server gates that read
  // on user:read:admin over the whole fleet, so a caller without it is not sent to
  // ask (#3934) and gets no Groups row rather than a wrong "none".
  const groups = useRead(
    myGroupsQuery,
    () => canFleet(me.data, "user", "read", "admin") && ([me.data!.user.id] as const),
    { retry: false },
  );
  // The server reports a session that can change nothing (the guest login on a
  // public lab), so the page offers none of its self-service writes.
  const readOnly = () => !!me.data?.read_only;
  const updateProfile = useUpdateProfile();
  const changePassword = useChangePassword();
  const sessions = useSessions();
  const revokeSession = useRevokeSession();
  const revokeAllSelf = useRevokeAllSelfSessions();

  // Sessions and API tokens are both bearer credentials, split by their kind so each
  // renders in its own section: a session is a web login, a token one you minted for
  // the CLI or API.
  const sessionRows = () => (sessions.data ?? []).filter((s) => s.kind === "session");
  const tokenRows = () => (sessions.data ?? []).filter((s) => s.kind === "token");

  // The id currently being revoked, so only that row's button spins.
  const [revoking, setRevoking] = createSignal<string | null>(null);
  async function revoke(s: Session) {
    setRevoking(s.id);
    const r = await revokeSession(s.id);
    // Revoking the current session signs it out: the auth guard redirects on the
    // /auth/me invalidation, so no page-level note is needed. Only a failure surfaces.
    if (!r.ok) setProfileMsg({ tone: "error", text: r.message });
    setRevoking(null);
  }
  // Bulk-revoke all of your own sessions or tokens. The server keeps the credential you
  // are on, so this never signs you out. Confirmed, since it ends everything of that kind.
  const [revokingAll, setRevokingAll] = createSignal<"session" | "token" | null>(null);
  async function revokeAll(purpose: "session" | "token") {
    const noun = purpose === "session" ? "other sessions" : "API tokens";
    if (!(await confirmAction({ title: `Revoke all your ${noun}?`, body: "You stay signed in on this one.", confirmLabel: `Revoke ${noun}`, tone: "danger" }))) return;
    setRevokingAll(purpose);
    const r = await revokeAllSelf(purpose);
    if (!r.ok) setProfileMsg({ tone: "error", text: r.message });
    setRevokingAll(null);
  }

  // Create an API token for yourself: a required description and an optional lifetime.
  // The secret comes back once, shown copyable in the drawer; the list then refreshes.
  const [tokenOpen, setTokenOpen] = createSignal(false);
  const [tokenDesc, setTokenDesc] = createSignal("");
  const [tokenTtl, setTokenTtl] = createSignal<number | "">(90);
  const [tokenBusy, setTokenBusy] = createSignal(false);
  const [tokenErr, setTokenErr] = createSignal<string | null>(null);
  const [newToken, setNewToken] = createSignal<string | null>(null);
  // A token's value is shown once, in the drawer that asked for it: closed
  // before the answer, the value is lost, and the person is told so (#4180).
  const tokenSave = createFormSave(() => void toast.warning("The token was made. Its value cannot be shown, so revoke it."));
  let tokenAsk = 0;
  function openCreateToken() {
    tokenAsk++;
    setTokenBusy(false);
    setTokenDesc("");
    setTokenTtl(90);
    setTokenErr(null);
    setNewToken(null);
    setTokenOpen(true);
  }
  async function createToken() {
    const mine = ++tokenAsk;
    const shown = () => mine === tokenAsk && tokenOpen();
    setTokenBusy(true);
    setTokenErr(null);
    const ttl = typeof tokenTtl() === "number" ? (tokenTtl() as number) : undefined;
    try {
      await tokenSave.run(async () => {
        const r = await createSelfToken(tokenDesc().trim(), ttl);
        if (!r.ok) throw { detail: r.message };
        if (shown()) setNewToken(r.token);
        await sessions.refetch?.();
      });
    } catch (e) {
      if (shown()) setTokenErr(describeError(e));
    } finally {
      if (mine === tokenAsk) setTokenBusy(false);
    }
  }
  async function copyToken() {
    const t = newToken();
    if (t) await navigator.clipboard.writeText(t);
  }

  // Seed the editable field once, when /auth/me first resolves, so later keystrokes
  // are not clobbered by the query settling.
  const [label, setLabel] = createSignal("");
  const [seeded, setSeeded] = createSignal(false);
  // The label as last seeded or saved, which a save compares with (#4182).
  let opened = "";
  createEffect(
    () => me.data?.person,
    (h) => {
      if (h && !seeded()) {
        opened = h.label ?? "";
        setLabel(opened);
        setSeeded(true);
      }
    },
  );

  const [profileMsg, setProfileMsg] = createSignal<Note>(null);
  const [profileBusy, setProfileBusy] = createSignal(false);
  async function saveProfile(e: SubmitEvent) {
    e.preventDefault();
    setProfileBusy(true);
    setProfileMsg(null);
    const next = label().trim();
    const changed = changedFields({ label: opened.trim() }, { label: next });
    const r = hasChanges(changed) ? await updateProfile(changed) : ({ ok: true } as const);
    if (r.ok) opened = next;
    setProfileMsg(r.ok ? { tone: "success", text: "Profile saved." } : { tone: "error", text: r.message });
    setProfileBusy(false);
  }

  // The avatar preview: the first two letters of the label being typed, or of
  // the username when it is blank, matching the sidebar avatar. A live preview of how
  // you appear (a real image lands later, see the profile-picture issue).
  const initials = () => (label().trim() || human()?.username || "").slice(0, 2).toUpperCase();

  const [current, setCurrent] = createSignal("");
  const [next, setNext] = createSignal("");
  const [confirmation, setConfirmation] = createSignal("");
  const [pwMsg, setPwMsg] = createSignal<Note>(null);
  const [pwBusy, setPwBusy] = createSignal(false);
  // A password-policy rejection (the server denylist) renders inline under the new
  // password field, like the client checks; other messages stay in the card note.
  const [pwFieldError, setPwFieldError] = createSignal<string | null>(null);
  // The change-password form lives in a slide-over so the page stays a compact
  // Profile + Access, rather than a third stacked form.
  const [pwOpen, setPwOpen] = createSignal(false);
  // What was typed lives here, not in the drawer, so closing it empties it.
  function closePassword() {
    setCurrent("");
    setNext("");
    setConfirmation("");
    setPwFieldError(null);
    setPwMsg(null);
    setPwOpen(false);
  }
  async function savePassword() {
    if (next() !== confirmation()) {
      setPwMsg({ tone: "error", text: "The new passwords do not match." });
      return;
    }
    setPwBusy(true);
    setPwMsg(null);
    setPwFieldError(null);
    const r = await changePassword(current(), next());
    if (r.ok) {
      closePassword();
      // Feedback lands on the page (the drawer just closed).
      setProfileMsg({ tone: "success", text: "Password changed." });
    } else if (isPasswordPolicyMessage(r.message)) {
      setPwFieldError(r.message);
    } else {
      setPwMsg({ tone: "error", text: r.message });
    }
    setPwBusy(false);
  }

  const human = () => me.data?.person;

  // The avatar image, fetched as base64 and wrapped in a data URL, only when the
  // user actually has one (has_avatar rides on /auth/me, so no fetch fires
  // for a user without a picture). A change refetches both the flag and the image.
  const avatar = useRead(myAvatarQuery, () => !!human()?.has_avatar && ([] as const));
  const avatarUrl = () => avatar.data;
  const [avatarMsg, setAvatarMsg] = createSignal<Note>(null);
  let avatarFileInput: HTMLInputElement | undefined;

  async function onPickAvatar(e: Event) {
    const file = (e.currentTarget as HTMLInputElement).files?.[0];
    if (!file) return;
    const r = await setMyAvatar(file);
    if (r.ok) {
      await me.refetch?.(); // refresh has_avatar so the flag and image agree
      revalidate(myAvatarQuery.key);
      setAvatarMsg({ tone: "success", text: "Profile picture updated." });
    } else {
      setAvatarMsg({ tone: "error", text: r.message });
    }
  }

  async function onRemoveAvatar() {
    const r = await removeMyAvatar();
    if (r.ok) {
      await me.refetch?.();
      revalidate(myAvatarQuery.key);
      setAvatarMsg(null);
    } else {
      setAvatarMsg({ tone: "error", text: r.message });
    }
  }

  // The slide-over bodies are components, not inline JSX, so that each one renders
  // INSIDE the Drawer's action-slot provider and can register its own buttons. They
  // close over this component's signals, so nothing is threaded through props. The
  // token drawer has two: the create form, and the show-once reveal that replaces it,
  // each binding its own action as it mounts.
  const PasswordBody = () => {
    useFormActions().bind({
      submitLabel: "Change password",
      submitIcon: Save,
      submit: () => void savePassword(),
      busy: pwBusy,
      disabled: () => !current() || !next() || next() !== confirmation() || !!passwordError(next(), human()?.username),
      cancel: closePassword,
    });
    return (
      <form onSubmit={(e) => { e.preventDefault(); void savePassword(); }} class="flex flex-col gap-3">
        <div>
          <label class="eyebrow mb-1.5 block" for="pw-current">Current password</label>
          <input
            id="pw-current"
            type="password"
            autocomplete="current-password"
            class="input input-bordered w-full font-data"
            value={current()}
            onInput={(e) => setCurrent(e.currentTarget.value)}
            disabled={pwBusy()}
            aria-required="true"
          />
        </div>
        <div>
          <label class="eyebrow mb-1.5 block" for="pw-new">New password</label>
          <PasswordField id="pw-new" value={next()} onInput={(v) => { setNext(v); setPwFieldError(null); }} username={human()?.username} disabled={pwBusy()} serverError={pwFieldError()} required generate />
          <p class="mt-1 text-[11px] text-faint">At least 12 characters, not a common password.</p>
        </div>
        <div>
          <label class="eyebrow mb-1.5 block" for="pw-confirm">Confirm new password</label>
          <input
            id="pw-confirm"
            type="password"
            autocomplete="new-password"
            class="input input-bordered w-full font-data"
            value={confirmation()}
            onInput={(e) => setConfirmation(e.currentTarget.value)}
            disabled={pwBusy()}
            aria-required="true"
          />
          <Show when={confirmation() && next() !== confirmation()}>
            <p class="mt-1 text-[11px] text-error">Passwords do not match.</p>
          </Show>
        </div>
        <Note note={pwMsg()} />
      </form>
    );
  };

  const TokenFormBody = () => {
    useFormActions().bind({
      tell: tokenSave.tell,
      slowNote: "Still creating. If you leave now, you will never see the token's value.",
      submitLabel: "Create token",
      submitIcon: Plus,
      submit: () => void createToken(),
      busy: tokenBusy,
      disabled: () => !tokenDesc().trim() || !!tokenTtlError(tokenTtl()),
      cancel: () => setTokenOpen(false),
    });
    return (
      <form onSubmit={(e) => { e.preventDefault(); void createToken(); }} class="flex flex-col gap-3">
        <div>
          <label class="eyebrow mb-1.5 block" for="tok-desc">Description</label>
          <input
            id="tok-desc"
            class="input input-bordered w-full"
            placeholder="What is this token for? (e.g. CI pipeline)"
            value={tokenDesc()}
            onInput={(e) => setTokenDesc(e.currentTarget.value)}
            disabled={tokenBusy()}
            aria-required="true"
          />
          <p class="mt-1 text-[11px] text-faint">Required, so you can tell your tokens apart later.</p>
        </div>
        <div>
          <label class="eyebrow mb-1.5 block" for="tok-ttl">Expires in (days)</label>
          <input
            id="tok-ttl"
            type="number"
            class={["input input-bordered w-full font-data", { "input-error": !!tokenTtlError(tokenTtl()) }]}
            value={tokenTtl()}
            onInput={(e) => setTokenTtl(e.currentTarget.value === "" ? "" : Number(e.currentTarget.value))}
            disabled={tokenBusy()}
          />
          <Show when={tokenTtlError(tokenTtl())}>{(msg) => <p class="mt-1 text-[11px] text-error">{msg()}</p>}</Show>
          <p class="mt-1 text-[11px] text-faint">Default 90, maximum 365. Every token is time-bounded.</p>
        </div>
        <Show when={tokenErr()}>
          <div role="alert" class="alert alert-error alert-soft text-sm"><span>{tokenErr()}</span></div>
        </Show>
      </form>
    );
  };

  const TokenRevealBody = () => {
    useFormActions().bind({
      submitLabel: "Done",
      submitIcon: Check,
      submit: () => setTokenOpen(false),
    });
    return (
      <div class="flex flex-col gap-3">
        <div role="alert" class="alert alert-success alert-soft text-sm">
          <span>Token created. Copy it now: for your security it is not shown again.</span>
        </div>
        <div>
          <label class="eyebrow mb-1.5 block" for="tok-secret">Your new token</label>
          <div class="flex gap-2">
            <input id="tok-secret" readonly class="input input-bordered w-full font-data text-xs" value={newToken()!} />
            <Button icon={Copy} onClick={copyToken}>Copy</Button>
          </div>
        </div>
      </div>
    );
  };


  return (
    <section class="og-stack flex flex-col">
      <div class="grid gap-4">
        {/* Profile card */}
        <form onSubmit={saveProfile} class="card border border-base-300 bg-base-200">
          <div class="card-body gap-3">
            <h2 class="card-title text-base">Profile</h2>
            {/* Avatar: the profile picture when set, else initials from the label. */}
            <div class="flex items-center gap-3">
              <Show
                when={avatarUrl()}
                fallback={
                  <div class="avatar avatar-placeholder">
                    <div class="w-16 rounded-full bg-linear-to-br from-primary to-info text-primary-content">
                      <span class="font-data text-lg font-bold uppercase">{initials()}</span>
                    </div>
                  </div>
                }
              >
                <div class="avatar">
                  <div class="w-16 rounded-full">
                    <img src={avatarUrl()!} alt="Your profile picture" />
                  </div>
                </div>
              </Show>
              <div class="flex flex-col gap-1">
                <input
                  type="file"
                  accept="image/jpeg,image/png,image/webp"
                  class="hidden"
                  ref={avatarFileInput}
                  onChange={onPickAvatar}
                />
                <Show when={!readOnly()}>
                  <Button size="sm" onClick={() => avatarFileInput?.click()}>Upload</Button>
                  <Show when={human()?.has_avatar}>
                    <Button size="sm" intent="danger" onClick={onRemoveAvatar}>Remove</Button>
                  </Show>
                </Show>
              </div>
            </div>
            <Note note={avatarMsg()} />
            <KVStacked label="Username" hint="Your sign-in name. An administrator can change it." value={human()?.username ?? ""} />
            <FieldRow bind="label" eyebrow>
              <input
                type="text"
                class="input input-bordered w-full"
                value={label()}
                onInput={(e) => setLabel(e.currentTarget.value)}
                disabled={profileBusy() || readOnly()}
              />
            </FieldRow>
            <KVStacked
              label="Email"
              hint="An administrator sets your email."
              value={human()?.email || <span class="text-faint">not set</span>}
            />
            <Note note={profileMsg()} />
            <Show when={!readOnly()}>
              <div class="card-actions mt-1 justify-between border-t border-base-300 pt-3">
                <Button icon={Key} onClick={() => setPwOpen(true)}>Change password</Button>
                <Button type="submit" intent="action" icon={Save} loading={profileBusy()}>Save profile</Button>
              </div>
            </Show>
          </div>
        </form>

        {/* Access: read-only, teaches the identity model this page operates under. */}
        <div class="card border border-base-300 bg-base-200">
          <div class="card-body gap-3">
            <h2 class="card-title text-base">Access</h2>
            <p class="text-xs text-faint">
              You are a <span class="font-data text-base-content/70">{kindLabel(me.data?.user.kind ?? "")}</span> user. Your
              permissions are the flattened union of the roles granted to you; the server enforces them on every request
              (this is a hint, not the authority).
            </p>
            <dl class="flex flex-col divide-y divide-base-300 rounded-box border border-base-300" data-testid="access-rows">
              <For each={me.data?.grants ?? []} fallback={<AccessRow label="Roles" value={<span class="text-faint">none</span>} />}>
                {(g) => (
                  <AccessRow
                    label="Role"
                    value={
                      <span class="flex flex-wrap items-baseline gap-x-2">
                        <span class="font-data text-sm">{g.role}</span>
                        <Tooltip as="span" tabIndex={0} class="text-xs text-muted" content={g.scope_id}>{scopeWords(g)}</Tooltip>
                      </span>
                    }
                  />
                )}
              </For>
              <Show when={groups.data}>
                <AccessRow
                  label="Groups"
                  value={
                    <Show when={groups.data!.length} fallback={<span class="text-faint">none</span>}>
                      <span class="flex flex-wrap gap-1.5">
                        <For each={groups.data}>{(g) => <span class="badge badge-ghost badge-sm">{g.name}</span>}</For>
                      </span>
                    </Show>
                  }
                />
              </Show>
            </dl>
            <div>
              {/* Closed by default: an admin holds well over a hundred, and the
                  count is the fact most visits want. */}
              <Collapsible
                title={<>Permissions ({me.data?.permissions.length ?? 0})</>}
                triggerClass="eyebrow group mb-1.5 flex cursor-pointer items-center gap-1 rounded-field focus:outline-none focus-visible:ring-1 focus-visible:ring-primary/60"
              >
                <div class="flex flex-wrap gap-1.5">
                  <For each={me.data?.permissions ?? []} fallback={<span class="text-xs text-faint">none</span>}>
                    {(p) => <Tooltip as="span" tabIndex={0} class="badge badge-ghost font-data text-[11px]" content={p === ">" ? "The > wildcard: every permission" : undefined}>{permissionLabel(p)}</Tooltip>}
                  </For>
                </div>
              </Collapsible>
            </div>
          </div>
        </div>

        {/* Alarm subscriptions: the door to the caller's own action rules (#1355). */}
        <Show when={can(me.data, "notification", "subscribe")}>
          <div class="card border border-base-300 bg-base-200" data-testid="profile-subscriptions">
            <div class="card-body flex-row items-center justify-between gap-3">
              <div class="flex items-center gap-1.5">
                <h2 class="card-title text-base">Alarm subscriptions</h2>
                <InfoTip
                  label="Alarm subscriptions"
                  text="Rules you write for yourself: when an alarm on a component you can read is raised or cleared, you are told in your inbox or by email."
                />
              </div>
              <a href={withBase("/profile/subscriptions")} class="btn btn-quiet btn-sm gap-1.5">
                <Bell size={15} />
                Manage subscriptions
              </a>
            </div>
          </div>
        </Show>

        {/* Single sign-on (#2362): the caller's own identity links. */}
        <Show when={!readOnly()}>
          <SelfIdentityLinks />
        </Show>

        {/* Sessions: the browsers and devices the caller is signed in from, each revocable. */}
        <div class="card border border-base-300 bg-base-200">
          <div class="card-body gap-3">
            <div class="flex items-center justify-between gap-2">
              <h2 class="card-title text-base">Sessions</h2>
              <Show when={sessionRows().length > 1 && !readOnly()}>
                <Button intent="danger" size="xs" icon={LogOut} loading={revokingAll() === "session"} onClick={() => revokeAll("session")}>Revoke all</Button>
              </Show>
            </div>
            <p class="text-xs text-faint">
              Devices and browsers you are signed in from. Each <span class="font-data text-base-content/70">session</span>
              {" "}expires on its own; revoke anything you do not recognize, and revoking the one you are using signs you out.
              The credential secret is never shown here, only its <span class="font-data text-base-content/70">ogp_</span> locator.
            </p>
            <Show when={sessions.error}>
              <div role="alert" class="alert alert-error alert-soft text-sm"><span>Could not load your sessions.</span></div>
            </Show>
            <SessionsList sessions={sessionRows()} revoking={revoking()} onRevoke={readOnly() ? undefined : revoke} emptyLabel="No active sessions." />
          </div>
        </div>

        {/* API tokens: credentials the caller minted for the CLI or API, each revocable. */}
        <div class="card border border-base-300 bg-base-200">
          <div class="card-body gap-3">
            <div class="flex items-center justify-between gap-2">
              <h2 class="card-title text-base">API tokens</h2>
              <div class="flex items-center gap-2">
                <Show when={tokenRows().length > 0 && !readOnly()}>
                  <Button intent="danger" size="xs" icon={Trash} loading={revokingAll() === "token"} onClick={() => revokeAll("token")}>Revoke all</Button>
                </Show>
                <Show when={!readOnly()}>
                  <Button intent="action" size="xs" icon={Plus} onClick={openCreateToken}>Create token</Button>
                </Show>
              </div>
            </div>
            <p class="text-xs text-faint">
              Tokens you minted for the CLI or API. Each <span class="font-data text-base-content/70">token</span> is
              time-bounded and expires on its own; revoke any you no longer use. The token secret is never shown here, only
              its <span class="font-data text-base-content/70">ogp_</span> locator.
            </p>
            <Show when={sessions.error}>
              <div role="alert" class="alert alert-error alert-soft text-sm"><span>Could not load your tokens.</span></div>
            </Show>
            <SessionsList sessions={tokenRows()} revoking={revoking()} onRevoke={readOnly() ? undefined : revoke} emptyLabel="No API tokens." />
          </div>
        </div>
      </div>

      <Drawer open={pwOpen()} onClose={closePassword} title="Change password">
        <PasswordBody />
      </Drawer>

      <Drawer open={tokenOpen()} onClose={() => setTokenOpen(false)} title="Create API token">
        <Show when={newToken()} fallback={<TokenFormBody />}>
          <TokenRevealBody />
        </Show>
      </Drawer>
    </section>
  );
}

type Note = { tone: "success" | "error"; text: string } | null;

// Note renders a soft success/error banner, or nothing.
function Note(props: { note: Note }) {
  return (
    <Show when={props.note}>
      <div
        role="alert"
        class={["alert alert-soft text-sm", { "alert-success": props.note!.tone === "success", "alert-error": props.note!.tone === "error" }]}
      >
        <span>{props.note!.text}</span>
      </div>
    </Show>
  );
}
