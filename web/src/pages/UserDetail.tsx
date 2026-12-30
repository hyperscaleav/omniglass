import { changing } from "../lib/read_only";
import { entityLabel } from "../lib/entities";
import { changedFields, hasChanges, createUnsure, fieldMarks, rebase, type FieldMark } from "../lib/changes";
import { For, Show, createEffect, createMemo, createSignal } from "solid-js";
import type { JSX } from "@solidjs/web";
import { query, useSearchParams } from "@solidjs/router";
import { useRead, revalidated } from "../lib/read";
import GrantBuilder, { type SentGrant } from "../components/GrantBuilder";
import { RelatedList } from "../components/DetailShell";
import KVStacked from "../components/KVStacked";
import { Ban, Eye, Key, LogOut, Mask, Trash, X } from "../components/icons";
import PasswordField from "../components/PasswordField";
import Button from "../components/Button";
import SessionsList from "../components/SessionsList";
import IdentityLinksList from "../components/IdentityLinksList";
import { useUserIdentityLinks, useLinkIdentity, useUnlinkIdentity, type IdentityLink } from "../lib/identityLinks";
import { useUserSessions, useRevokeUserSession, useRevokeAllUserSessions, type Session } from "../lib/sessions";
import { useBlades, useBladeEdit } from "../lib/blades";
import type { BladeDef } from "../lib/blades";
import type { TreeNode } from "../lib/treeselect";
import type { ExistingGrant, GrantRef, ScopeOp } from "../lib/grantdraft";
import {
  type User, type ScopeKind, type UpdateUser,
  USERS_KEY, rolesQuery, userQuery, getUser, updateUser, createGrant, revokeGrant, setUserActive,
  archiveUser, restoreUser, purgeUser, resetUserPassword,
  setUserAvatar, removeUserAvatar, userAvatarQuery,
  userName, kindBadge, kindLabel, userInitials,
} from "../lib/users";
import { useMe, can, canFleet } from "../lib/auth";
import { useEditParam } from "../lib/editurl";
import { firstParam } from "../lib/drawer_address";
import { actingAs, impersonate } from "../lib/impersonation";
import { describeError } from "../lib/format";
import { handleError, emailError, passwordError, isPasswordPolicyMessage } from "../lib/validate";
import { locationsQuery } from "../lib/locations";
import { systemsQuery } from "../lib/systems";
import { componentsQuery } from "../lib/components";
import { confirmAction, confirmDelete } from "../lib/confirm";
import Tooltip from "../components/ui/Tooltip";
import type { Step } from "../lib/leave_guard";

// UserDetail is a user's blade body under the read -> Edit -> Save contract.
// Read mode shows the profile facts, the user groups the user belongs to (a drill to the
// group when the Users page is the root), the grants (read-only chips), and the
// impersonate actions. The header pencil opens edit mode: the profile becomes
// inputs, the grant builder goes live, and the footer reveals Disable / Enable;
// Save commits the profile and grant changes as one session. The lifecycle ladder
// runs Disable (reversible suspend) -> Archive (soft delete, reversible) -> Purge
// (permanent), the reversible toggle in the left slot and the escalating steps in
// the kebab.
export function UserDetail(props: { id: string }) {
  const me = useMe();
  const blades = useBlades();
  const edit = useBladeEdit();
  const canUpdate = () => can(me.data, "user", "update");
  const canArchive = () => can(me.data, "user", "archive");
  const canPurge = () => can(me.data, "user", "purge", "admin");
  const canResetPassword = () => can(me.data, "user", "reset-password");
  const canSetAvatar = () => can(me.data, "user", "set-avatar");
  const canRevokeSession = () => can(me.data, "user", "revoke-session");
  // Starting an impersonation takes the permission over the whole fleet, is refused
  // on an owner, and does not nest inside another one: the server's own rules.
  const canImpersonate = () => canFleet(me.data, "user", "impersonate") && !isOwnerTarget() && !actingAs();
  const canLinkIdentity = () => can(me.data, "user", "link-identity");
  const revokeAllSessions = useRevokeAllUserSessions(props.id);
  // An owner's credentials cannot be revoked by anyone (the takeover guard, server-side).
  // Detect it from the target's grants so the console hides the revoke affordances rather
  // than offering an action that would 403: an admin can see an owner's sessions, not end
  // them. The capability-escalation half of the guard is rarer and still errors gracefully.
  const isOwnerTarget = () => (p()?.grants ?? []).some((g) => g.role === "owner");
  // The admin reset-password panel (toggled from the kebab): its own new-password
  // field, a server-policy error routed inline, and a "set" confirmation.
  const [resetting, setResetting] = createSignal(false);
  const [resetPw, setResetPw] = createSignal("");
  const [resetBusy, setResetBusy] = createSignal(false);
  const [resetPwErr, setResetPwErr] = createSignal<string | null>(null);
  const [resetDone, setResetDone] = createSignal(false);
  // Fetch by id, not from the directory list (which hides archived users),
  // so the blade still resolves a user it just soft-deleted and can offer Restore
  // / Purge. Mutations invalidate the USERS_KEY prefix, covering this and the list.
  const user = useRead(userQuery, () => [props.id] as const);
  const p = () => user.data ?? null;
  const refresh = () => revalidated(USERS_KEY);
  const [actErr, setActErr] = createSignal<string | null>(null);

  // The profile picture, fetched as a data URL only when the user has one
  // (has_avatar rides on the detail read, so a pictureless user fires no request).
  // Shown in the header, and (for an admin who can set it) managed in the edit blade.
  const avatar = useRead(userAvatarQuery, () => (p()?.person?.has_avatar ?? false) && ([props.id] as const), { refetchOnFocus: false });
  const avatarUrl = () => avatar.data ?? null;
  let avatarFileInput: HTMLInputElement | undefined;

  async function onPickAvatar(e: Event) {
    const pr = p();
    const file = (e.currentTarget as HTMLInputElement).files?.[0];
    if (!pr || !file) return;
    setActErr(null);
    try {
      await setUserAvatar(pr.id, file);
      refresh(); // reads the user and its picture again (both sit under USERS_KEY), so the flag and image agree
    } catch (er) {
      setActErr(describeError(er));
    }
  }

  async function onRemoveAvatar() {
    const pr = p();
    if (!pr) return;
    setActErr(null);
    try {
      await removeUserAvatar(pr.id);
      refresh();
    } catch (er) {
      setActErr(describeError(er));
    }
  }

  const editing = () => edit.editing();
  const canDrillGroups = () => blades.stack()[0]?.kind === "user";

  const [username, setUsername] = createSignal("");
  const [label, setLabel] = createSignal("");
  const [email, setEmail] = createSignal("");
  let grantCommit: (step?: Step) => Promise<void> = async () => {};
  let grantCancel: () => void = () => {};
  let grantDirty: () => boolean = () => false;

  // Seed the profile inputs from the user when edit mode opens.
  // The fields as the form opened, which a save compares with (#4182).
  let opened = { username: "", label: "", email: "" };
  const unsure = createUnsure<FieldMark>();
  createEffect(() => edit.editing(), (isEditing) => {
    if (isEditing) {
      const h = p()?.person;
      unsure.clear();
      opened = { username: h?.username ?? "", label: h?.label ?? "", email: h?.email ?? "" };
      setUsername(opened.username);
      setLabel(opened.label);
      setEmail(opened.email);
    }
  });

  edit.bind({
    editable: canUpdate,
    // Gate the footer Save on the inline rules (the same handle/email rules the
    // server enforces), so an invalid username or email cannot be committed.
    valid: () => !handleError(username()) && !emailError(email()),
    // Staged grants are picked, not typed, and still the person's (#4181).
    dirty: () => grantDirty(),
    // The left slot is the reversible state toggle for the lifecycle ladder: an
    // archived account restores (Restore), a live one toggles Disable / Enable.
    destructive: () => {
      const pr = p();
      if (!pr) return undefined;
      if (pr.archived_at) {
        return canArchive() ? { label: "Restore", tone: "ok", onClick: doRestore } : undefined;
      }
      if (!canUpdate()) return undefined;
      return pr.active
        ? { label: "Disable", tone: "warn", onClick: () => toggleActive(pr) }
        : { label: "Enable", tone: "ok", onClick: () => toggleActive(pr) };
    },
    // The kebab holds the escalating delete (Archive when live, Purge when
    // archived, both red and confirmed) and impersonate (not on self).
    secondary: () => {
      const pr = p();
      if (!pr) return [];
      const items: { label: string; icon?: JSX.Element; tone?: "danger"; onClick: () => void }[] = [];
      if (pr.archived_at) {
        if (canPurge()) items.push({ label: "Purge", icon: <Trash size={15} />, tone: "danger", onClick: doPurge });
      } else if (canArchive()) {
        items.push({ label: "Archive", icon: <Ban size={15} />, tone: "danger", onClick: doArchive });
      }
      if (pr.person && canResetPassword() && pr.id !== me.data?.user?.id) {
        items.push({ label: "Reset password", icon: <Key size={15} />, onClick: startReset });
      }
      if (canImpersonate() && pr.id !== me.data?.user?.id) {
        items.push({ label: "View as", icon: <Eye size={15} />, onClick: () => doImpersonate(pr, "view_as") });
        items.push({ label: "Act as", icon: <Mask size={15} />, onClick: () => doImpersonate(pr, "act_as") });
      }
      // Bulk session/token revoke, alongside the per-row Revoke in the Sessions section
      // and gated by the same capability: end every session or every token at once. Hidden
      // on an owner target, whose credentials the takeover guard makes un-revocable.
      if (canRevokeSession() && !isOwnerTarget()) {
        items.push({ label: "Revoke all sessions", icon: <LogOut size={15} />, tone: "danger", onClick: () => doRevokeAll("session") });
        items.push({ label: "Revoke all tokens", icon: <Trash size={15} />, tone: "danger", onClick: () => doRevokeAll("token") });
      }
      return items;
    },
    save: async (step) => {
      setActErr(null);
      const wire = (f: typeof opened) => ({ username: f.username.trim(), label: f.label.trim(), email: f.email.trim() });
      let patch: UpdateUser = {};
      // The word on screen for each field.
      const said: Record<string, string> = { username: "the username", label: "the name", email: "the email" };
      try {
        // What got no answer is read again first; a read that fails stops here.
        const got = unsure.any() ? await unsure.settle(() => getUser(props.id)) : undefined;
        if (got) {
          const h = got.now.person;
          rebase(opened, wire({ username: username(), label: label(), email: email() }), got.marks, { username: h?.username ?? "", label: h?.label ?? "", email: h?.email ?? "" });
        }
        if (p()?.person) patch = changedFields(wire(opened), wire({ username: username(), label: label(), email: email() }));
        if (hasChanges(patch)) await step(unsure.sent(fieldMarks(opened, patch), updateUser(props.id, patch)), Object.keys(patch).map((k) => said[k]));
        // What landed is what a retry compares with, should the grants fail.
        Object.assign(opened, patch);
        await grantCommit(step);
      } catch (e) {
        // Show what is stored now. The slot says why beside Save (SaveError).
        await revalidated(USERS_KEY);
        throw e; // keep edit mode open for a retry
      }
      await revalidated(USERS_KEY);
    },
    cancel: () => {
      setActErr(null);
      grantCancel();
    },
  });

  // The blade's edit mode composes with its id deep link (#759): ?open=<id>&edit=1
  // opens this blade already editing once its data has loaded (and the caller can
  // update it), which is also how the create flow hands off. Gated on the URL
  // naming THIS blade: a stale ?edit=1 beside another user's id (or none) must not
  // flip a blade the operator merely clicked open into edit.
  const [searchParams] = useSearchParams();
  const linked = () => (firstParam(searchParams.open) ?? firstParam(searchParams.u)) === props.id;
  useEditParam(edit, { ready: () => !!user.data && linked(), canUpdate });

  async function toggleActive(pr: User) {
    setActErr(null);
    try {
      await setUserActive(pr.id, !pr.active);
      refresh();
    } catch (e) {
      setActErr(describeError(e));
    }
  }

  async function doArchive() {
    const pr = p();
    if (!pr || !(await confirmDelete({ kind: "user", name: userName(pr), verb: "Archive", consequence: "They will be hidden and cannot sign in, reversibly. You can then purge them." }))) return;
    setActErr(null);
    try {
      await archiveUser(pr.id);
      // Archiving hides the user from the directory, so close its blade (like purge
      // and group delete). It stays restorable via the Show archived toggle.
      blades.close();
      refresh();
    } catch (e) {
      setActErr(describeError(e));
    }
  }

  async function doRestore() {
    const pr = p();
    if (!pr) return;
    setActErr(null);
    try {
      await restoreUser(pr.id);
      refresh();
    } catch (e) {
      setActErr(describeError(e));
    }
  }

  async function doPurge() {
    const pr = p();
    if (!pr || !(await confirmDelete({ kind: "user", name: userName(pr), verb: "Purge", consequence: "This permanently deletes the account and its grants and memberships. It cannot be undone. The audit trail is kept." }))) return;
    setActErr(null);
    try {
      await purgeUser(pr.id);
      // The user is gone, so close the blade first (this unmounts the body and
      // deactivates its detail query) and drop the dead detail cache, then refresh the
      // directory. Refreshing before closing would refetch the purged id and 404,
      // leaving the blade open on a broken state.
      blades.close();
      query.delete(userQuery.keyFor(pr.id));
      refresh();
    } catch (e) {
      setActErr(describeError(e));
    }
  }

  async function doImpersonate(pr: User, mode: "view_as" | "act_as") {
    setActErr(null);
    const r = await impersonate(pr.id, userName(pr), mode);
    if (!r.ok) setActErr(r.message);
  }

  // Bulk-revoke every one of the target's sessions or tokens from the kebab. Confirmed
  // (it signs the user out of all of that kind at once), scoped to purpose so one never
  // touches the other, then the Sessions section refetches from the invalidated query.
  async function doRevokeAll(purpose: "session" | "token") {
    const noun = purpose === "session" ? "sessions" : "API tokens";
    if (!(await confirmAction({ title: `Revoke all ${noun} for this user?`, body: `They are signed out of every ${purpose} at once.`, confirmLabel: `Revoke ${noun}`, tone: "danger" }))) return;
    setActErr(null);
    const r = await revokeAllSessions(purpose);
    if (!r.ok) setActErr(r.message);
  }

  function startReset() {
    setResetPw("");
    setResetPwErr(null);
    setResetDone(false);
    setResetting(true);
  }

  async function doReset() {
    const pr = p();
    if (!pr) return;
    setResetBusy(true);
    setResetPwErr(null);
    setResetDone(false);
    try {
      await resetUserPassword(pr.id, resetPw());
      setResetDone(true);
    } catch (e) {
      const msg = describeError(e);
      if (isPasswordPolicyMessage(msg)) setResetPwErr(msg);
      else setActErr(msg);
    } finally {
      setResetBusy(false);
    }
  }

  return (
    <Show when={p()} fallback={<p class="py-8 text-center text-sm text-faint">This user is no longer available.</p>}>
      {(pr) => (
        <div class="flex flex-col gap-4">
          <div class="flex items-center gap-3">
            <Show
              when={avatarUrl()}
              fallback={
                <div class="avatar avatar-placeholder">
                  <div class="w-12 rounded-full bg-linear-to-br from-primary to-info text-primary-content">
                    <span class="font-data text-sm font-bold uppercase">{userInitials(pr())}</span>
                  </div>
                </div>
              }
            >
              <div class="avatar">
                <div class="w-12 rounded-full">
                  <img src={avatarUrl()!} alt={userName(pr())} />
                </div>
              </div>
            </Show>
            <span class="flex items-center gap-1.5">
              <span class={kindBadge(pr().kind)}>{kindLabel(pr().kind)}</span>
              <Show when={pr().archived_at} fallback={<Show when={!pr().active}><span class="badge badge-soft badge-warning badge-sm">inactive</span></Show>}>
                <span class="badge badge-soft badge-error badge-sm">archived</span>
              </Show>
            </span>
          </div>

          <Show when={actErr()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{actErr()}</span></div>
          </Show>

          {/* Admin reset-password panel (toggled from the kebab). The set password
              stays copyable so the admin can hand it over; the user changes it after. */}
          <Show when={resetting()}>
            <div class="flex flex-col gap-2 rounded-box border border-warning/40 bg-warning/10 p-3">
              <div class="flex items-center justify-between">
                <span class="eyebrow">Reset password{pr().person ? ` for ${pr().person!.username}` : ""}</span>
                <Button reads square size="xs" icon={X} label="Close" onClick={() => setResetting(false)} />
              </div>
              <PasswordField id="reset-pw" value={resetPw()} onInput={(v) => { setResetPw(v); setResetPwErr(null); setResetDone(false); }} username={pr().person?.username} serverError={resetPwErr()} generate />
              <Show when={resetDone()}>
                <p class="text-xs text-success">Password set. Copy it above and share it with the user; they can change it after signing in.</p>
              </Show>
              <div class="flex justify-end gap-2">
                <Button reads onClick={() => setResetting(false)} disabled={resetBusy()}>Close</Button>
                <Button intent="action" onClick={doReset} loading={resetBusy()} disabled={!resetPw() || !!passwordError(resetPw(), pr().person?.username)}>Set password</Button>
              </div>
            </div>
          </Show>

          {/* Profile: facts in read mode, inputs in edit mode. */}
          <Show
            when={editing() && pr().person}
            fallback={
              <div class="grid grid-cols-2 gap-3 text-sm">
                <Show when={pr().person}>
                  <KVStacked label="Username" value={<span class="font-data">{pr().person!.username}</span>} />
                  <KVStacked label="Email" value={pr().person!.email || <span class="text-faint">not set</span>} />
                </Show>
                <Show when={pr().machine}>
                  <KVStacked bind="name" value={<span class="font-data">{pr().machine!.name}</span>} />
                </Show>
              </div>
            }
          >
            <div class="flex flex-col gap-3">
              <Show when={canSetAvatar()}>
                <div>
                  <label class="eyebrow mb-1.5 block">Profile picture</label>
                  <div class="flex items-center gap-3">
                    <Show
                      when={avatarUrl()}
                      fallback={
                        <div class="avatar avatar-placeholder">
                          <div class="w-16 rounded-full bg-linear-to-br from-primary to-info text-primary-content">
                            <span class="font-data text-lg font-bold uppercase">{userInitials(pr())}</span>
                          </div>
                        </div>
                      }
                    >
                      <div class="avatar">
                        <div class="w-16 rounded-full">
                          <img src={avatarUrl()!} alt={userName(pr())} />
                        </div>
                      </div>
                    </Show>
                    <div class="flex flex-col gap-1">
                      <input
                        type="file"
                        accept="image/jpeg,image/png,image/webp"
                        class="hidden"
                        ref={avatarFileInput}
                        onChange={changing(onPickAvatar)}
                      />
                      <Button size="sm" onClick={() => avatarFileInput?.click()}>Upload</Button>
                      <Show when={pr().person?.has_avatar}>
                        <Button size="sm" intent="danger" onClick={onRemoveAvatar}>Remove</Button>
                      </Show>
                    </div>
                  </div>
                </div>
              </Show>
              <div>
                <label class="eyebrow mb-1.5 block" for="edit-username">Username</label>
                <input id="edit-username" autocomplete="off" class={["input input-bordered w-full font-data", { "input-error": !!handleError(username()) }]} value={username()} placeholder="jordan" onInput={(e) => setUsername(e.currentTarget.value)} />
                <Show when={handleError(username())}>{(msg) => <p class="mt-1 text-[11px] text-error">{msg()}</p>}</Show>
              </div>
              <div>
                <label class="eyebrow mb-1.5 block" for="edit-display">Name</label>
                <input id="edit-display" autocomplete="off" class="input input-bordered w-full" value={label()} placeholder="Jordan Rivera" onInput={(e) => setLabel(e.currentTarget.value)} />
              </div>
              <div>
                <label class="eyebrow mb-1.5 block" for="edit-email">Email</label>
                <input id="edit-email" type="email" autocomplete="off" class={["input input-bordered w-full", { "input-error": !!emailError(email()) }]} value={email()} placeholder="jordan@example.com" onInput={(e) => setEmail(e.currentTarget.value)} />
                <Show when={emailError(email())}>{(msg) => <p class="mt-1 text-[11px] text-error">{msg()}</p>}</Show>
              </div>
            </div>
          </Show>

          {/* The groups the user belongs to: read-only, a drill to the group blade
              on the Users page. Membership is edited from the group, not here. */}
          <Show when={pr().groups?.length}>
            <RelatedList
              label="User groups"
              items={(pr().groups ?? []).map((g) => ({ id: g.id, kind: "group", name: g.name }))}
              empty="In no user groups."
              onOpen={!editing() && canDrillGroups() ? (item) => blades.push({ kind: "group", id: item.id }) : undefined}
            />
          </Show>

          <GrantEditor
            user={pr()}
            editing={editing()}
            canGrant={can(me.data, "user_grant", "create")}
            canRevoke={can(me.data, "user_grant", "delete")}
            onBind={(h) => { grantCommit = h.commit; grantCancel = h.cancel; grantDirty = h.dirty; }}
          />

          {/* Sessions: the target's active sign-ins and API tokens, each revocable.
              Only rendered when the caller holds user:revoke-session, so the
              affordance is hidden from an operator (a UI hint; the server is the
              authority, and it bounds every revoke to this user). */}
          <Show when={canRevokeSession()}>
            <SessionsSection id={pr().id} revocable={!isOwnerTarget()} />
          </Show>

          {/* Identity links (#2362): the identities at the identity provider this
              person signs in through by single sign-on. Shown to whoever may link,
              read-only on an owner (an owner links their own) and on yourself. */}
          <Show when={pr().person && canLinkIdentity()}>
            <IdentityLinksSection id={pr().id} linkable={!isOwnerTarget() && pr().id !== me.data?.user?.id} />
          </Show>
        </div>
      )}
    </Show>
  );
}

// SessionsSection lists a target user's active sessions and tokens on the admin
// blade, each with a Revoke. It reuses the same SessionsList presentation as the
// self-service Profile card; the server bounds every read and revoke to this
// user and never returns the secret. current is always false here (there is no
// "this request's own session" when viewing another user), so every row reads
// as "Revoke". Rendered only when the caller holds user:revoke-session. When the
// target is not revocable (an owner, per the takeover guard), the list stays read-only:
// the caller can see where the account is signed in but not end any of it.
function SessionsSection(props: { id: string; revocable: boolean }) {
  const sessions = useUserSessions(props.id);
  const revokeSession = useRevokeUserSession(props.id);
  const [revoking, setRevoking] = createSignal<string | null>(null);
  const [err, setErr] = createSignal<string | null>(null);
  // Split by kind so sessions and API tokens each render in their own section, matching
  // the self-service Profile card. current is always false here (viewing another
  // user), so every row reads as "Revoke".
  const sessionRows = () => (sessions.data ?? []).filter((s) => s.kind === "session");
  const tokenRows = () => (sessions.data ?? []).filter((s) => s.kind === "token");
  async function revoke(s: Session) {
    if (!(await confirmAction({ title: "Revoke this credential?", body: "The user is signed out of it immediately.", confirmLabel: "Revoke credential", tone: "danger" }))) return;
    setRevoking(s.id);
    setErr(null);
    const r = await revokeSession(s.id);
    if (!r.ok) setErr(r.message);
    setRevoking(null);
  }
  return (
    <div class="flex flex-col gap-4">
      <Show when={sessions.error}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>Could not load this user's sessions.</span></div>
      </Show>
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
      </Show>
      <Show when={!props.revocable}>
        <p class="text-xs text-faint">An owner's sessions and tokens cannot be revoked. You can see where the account is signed in, but not end it.</p>
      </Show>
      <div class="flex flex-col gap-2">
        <div class="eyebrow">Sessions</div>
        <p class="text-xs text-faint">
          Where this account is signed in. Revoke a <span class="font-data text-base-content/70">session</span> to sign
          it out at once. The credential secret is never shown, only its <span class="font-data text-base-content/70">ogp_</span> locator.
        </p>
        <SessionsList sessions={sessionRows()} revoking={revoking()} onRevoke={props.revocable ? revoke : undefined} emptyLabel="No active sessions." />
      </div>
      <div class="flex flex-col gap-2">
        <div class="eyebrow">API tokens</div>
        <p class="text-xs text-faint">
          Tokens this account minted for the CLI or API. Revoke any that should no longer work. The token secret is never
          shown, only its <span class="font-data text-base-content/70">ogp_</span> locator.
        </p>
        <SessionsList sessions={tokenRows()} revoking={revoking()} onRevoke={props.revocable ? revoke : undefined} emptyLabel="No API tokens." />
      </div>
    </div>
  );
}

// IdentityLinksSection lists a person's identity links on the admin blade and
// links a new one by its iss|sub identifier. It teaches the identifier's shape
// where it is typed, since the identifier is the whole of the trust: email
// never links. linkable is false for an owner or yourself (the server's
// takeover guard), leaving the list read-only with the reason.
function IdentityLinksSection(props: { id: string; linkable: boolean }) {
  const links = useUserIdentityLinks(props.id);
  const link = useLinkIdentity(props.id);
  const unlink = useUnlinkIdentity(props.id);
  const [identifier, setIdentifier] = createSignal("");
  const [busy, setBusy] = createSignal(false);
  const [unlinking, setUnlinking] = createSignal<string | null>(null);
  const [err, setErr] = createSignal<string | null>(null);
  async function onLink() {
    setBusy(true);
    setErr(null);
    const r = await link(identifier().trim());
    if (r.ok) setIdentifier("");
    else setErr(r.message);
    setBusy(false);
  }
  async function onUnlink(l: IdentityLink) {
    if (!(await confirmAction({ title: "Unlink this identity?", body: "Every session and token signed in through it ends now.", confirmLabel: "Unlink identity", tone: "danger" }))) return;
    setUnlinking(l.id);
    setErr(null);
    const r = await unlink(l.id);
    if (!r.ok) setErr(r.message);
    setUnlinking(null);
  }
  return (
    <div class="flex flex-col gap-2">
      <div class="eyebrow">Single sign-on</div>
      <p class="text-xs text-faint">
        The identities at the identity provider this person signs in through. Each is the provider's issuer and the
        person's subject there, <span class="font-data text-base-content/70">iss|sub</span>, exactly as its tokens carry
        them. An email address never links: whoever controls an address at a provider is not necessarily this person.
      </p>
      <Show when={links.error}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>Could not load this person's identity links.</span></div>
      </Show>
      <Show when={err()}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{err()}</span></div>
      </Show>
      <IdentityLinksList links={links.data ?? []} unlinking={unlinking()} onUnlink={props.linkable ? onUnlink : undefined} emptyLabel="Not linked: this person signs in with a password only." />
      <Show
        when={props.linkable}
        fallback={<p class="text-xs text-faint">An owner, and you yourself, link an identity from your own profile, which confirms your password.</p>}
      >
        <div class="flex items-end gap-2">
          <div class="min-w-0 flex-1">
            <label class="eyebrow mb-1.5 block" for="link-identifier">Identity (iss|sub)</label>
            <input
              id="link-identifier"
              autocomplete="off"
              class="input input-bordered input-sm w-full font-data"
              placeholder="https://login.example.com|248289761001"
              value={identifier()}
              onInput={(e) => { setIdentifier(e.currentTarget.value); setErr(null); }}
            />
          </div>
          <Button size="sm" intent="action" loading={busy()} disabled={!identifier().includes("|")} onClick={onLink}>Link</Button>
        </div>
        <p class="text-[11px] text-faint">
          The subject is in the provider's admin console, and an unlinked sign-in logs the whole identifier on the server's <code class="font-data">sso: sign-in refused</code> line.
        </p>
      </Show>
    </div>
  );
}

// GrantEditor wires the shared GrantBuilder to a user's direct grants. Read
// mode shows chips only (canGrant / canRevoke gated on `editing`); edit mode goes
// live and binds its commit up so the blade's Save applies the grant diff. Inherited
// grants (from a group) render read-only below in both modes and drill to the group.
function GrantEditor(props: { user: User; editing: boolean; canGrant: boolean; canRevoke: boolean; onBind: (h: { commit: (step?: Step) => Promise<void>; cancel: () => void; dirty: () => boolean }) => void }) {
  const blades = useBlades();
  const needTrees = () => props.canGrant || props.canRevoke;
  const roles = useRead(rolesQuery, () => props.canGrant && ([] as const));
  const locations = useRead(locationsQuery, () => needTrees() && ([] as const));
  const systems = useRead(systemsQuery, () => needTrees() && ([] as const));
  const components = useRead(componentsQuery, () => needTrees() && ([] as const));

  const nameOf = createMemo(() => {
    const m = new Map<string, string>();
    for (const e of locations.data ?? []) m.set(e.id, e.name);
    for (const e of systems.data ?? []) m.set(e.id, e.name);
    for (const e of components.data ?? []) m.set(e.id, e.name);
    return m;
  });

  const direct = (list: User["grants"]): ExistingGrant[] =>
    list
      .filter((g) => g.id && !g.group_id)
      .map((g) => ({ id: g.id!, role: g.role, scope_kind: g.scope_kind as ScopeKind, scope_id: g.scope_id ?? undefined, scope_op: (g.scope_op as ScopeOp) || undefined }));
  const current = createMemo<ExistingGrant[]>(() => direct(props.user.grants));
  const inherited = createMemo(() => props.user.grants.filter((g) => g.group_id));

  const entities = (kind: "location" | "system" | "component"): TreeNode[] => {
    const list = kind === "location" ? locations.data ?? [] : kind === "system" ? systems.data ?? [] : components.data ?? [];
    return list.map((e) => ({ id: e.id, value: e.id, label: e.name, parentId: e.parent, rank: 0 }));
  };

  async function onSave(diff: { adds: GrantRef[]; removes: ExistingGrant[] }, step: Step, sent: SentGrant) {
    for (const a of diff.adds) {
      await step(sent({ op: "add", item: a }, createGrant(props.user.id, { role: a.role, scope_kind: a.scope_kind, scope_id: a.scope_kind === "all" ? undefined : a.scope_id, scope_op: a.scope_kind === "all" ? undefined : a.scope_op })), "the grants");
    }
    for (const r of diff.removes) {
      await step(sent({ op: "remove", item: r }, revokeGrant(props.user.id, r.id)), "the grants");
    }
  }

  return (
    <div class="flex flex-col gap-2.5">
      <GrantBuilder
        userId={props.user.id}
        current={current()}
        roles={(roles.data ?? []).map((r) => ({ id: r.id, name: r.name, label: entityLabel(r), title: [r.description, `Grants: ${(r.effective_permissions ?? r.permissions).join(", ")}`].filter(Boolean).join("\n\n") }))}
        entities={entities}
        scopeName={(id) => nameOf().get(id)}
        canGrant={props.editing && props.canGrant}
        canRevoke={props.editing && props.canRevoke}
        onSave={onSave}
        read={async () => direct((await getUser(props.user.id)).grants)}
        reread={() => revalidated(USERS_KEY)}
        emptyText="No grants yet. This user can sign in but has no permissions."
        bind={props.onBind}
      />
      <Show when={inherited().length}>
        <div class="flex flex-col gap-1">
          <div class="eyebrow">Inherited from user groups</div>
          <div class="flex flex-wrap gap-1.5">
            <For each={inherited()}>
              {(g) => (
                <Tooltip as="span" tabIndex={0}
                  class="inline-flex items-center gap-1 rounded-field border border-dashed border-base-300 bg-base-100 py-[3px] pl-2.5 pr-2 text-xs"
                  content={`Inherited from the user group "${g.group_label ?? g.group}". Edit the user group to change it.`}
                >
                  <span class="font-data">{g.role} @ {g.scope_kind === "all" ? "all" : nameOf().get(g.scope_id ?? "") ?? g.scope_id}</span>
                  <span class="text-faint">from</span>
                  <Tooltip class="text-primary hover:underline" content="Open this user group" onClick={() => g.group_id && blades.push({ kind: "group", id: g.group_id })}>{g.group_label ?? g.group}</Tooltip>
                </Tooltip>
              )}
            </For>
          </div>
        </div>
      </Show>
    </div>
  );
}

function UserTitle(props: { id: string }) {
  const user = useRead(userQuery, () => [props.id] as const);
  return <>{user.data ? userName(user.data) : "User"}</>;
}

export const userBlade: BladeDef = {
  Title: (p) => <UserTitle id={p.id} />,
  Body: (p) => <UserDetail id={p.id} />,
};
