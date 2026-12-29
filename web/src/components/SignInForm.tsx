import { Show, createSignal } from "solid-js";
import { api, throughGate } from "../api/client";
import { NOT_REACHED, useGuestLogin, useLogin, useTokenLogin, type SignInResult } from "../lib/auth";
import { describeError } from "../lib/format";
import { useAuthStatus } from "../lib/authStatus";
import { leavingToSignIn, loadFresh } from "../lib/session_gate";
import Button from "./Button";

// SignInForm is every way to sign in: a username + password (the default,
// session-cookie path) or, behind a toggle, a pasted bearer token; single sign-on
// and the guest where the server offers them. The sign-in page and the box that
// opens over a page whose session ended (SignInBox) both draw it, so they cannot
// offer different ones.
export default function SignInForm(props: {
  // Called once the page may go on as the person who signed in.
  onSignedIn?: () => void;
  // The address to load when the page has to start fresh for somebody else;
  // unset loads this same page again.
  next?: () => string;
  // A message from outside the form (a refused single sign-on).
  notice?: string | null;
  // The form sits over a page with somebody's typing on it.
  over?: boolean;
}) {
  const login = useLogin();
  const tokenLogin = useTokenLogin();
  const guestLogin = useGuestLogin();

  const [mode, setMode] = createSignal<"password" | "token">("password");
  const [username, setUsername] = createSignal("");
  const [password, setPassword] = createSignal("");
  const [token, setTokenInput] = createSignal("");
  const [error, setError] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  const status = useAuthStatus();
  // Single sign-on (#2362): a provider is configured, so the form offers it. The
  // button leaves the page: the server's start route sends the browser to
  // the provider, which sends it back to the callback; a refusal lands on the
  // sign-in page with its code.
  const ssoProvider = () => (status.data?.sso_providers ?? [])[0];
  // Guest sign-in (#3226): on, the form offers one button that starts a
  // read-only session for the platform guest, with no password.
  const guest = () => status.data?.guest_enabled === true;
  // With guest sign-in on, the account form waits behind a quiet link, so the
  // owner and everyone else can still sign in with their own accounts.
  const [anotherUser, setAnotherUser] = createSignal(false);

  const canSubmit = () => (mode() === "password" ? !!username() && !!password() : !!token());

  async function run(signIn: (next?: string) => Promise<SignInResult>) {
    setError(null);
    setBusy(true);
    try {
      const result = await signIn(props.next?.());
      if (!result.ok) {
        setError(result.message);
        return;
      }
      props.onSignedIn?.();
    } catch (er) {
      setError(describeError(er));
    } finally {
      setBusy(false);
    }
  }

  const onGuest = () => run(guestLogin);
  async function onSso(provider: string) {
    // Leaving for a server that does not answer would leave the other tabs
    // stopped, with nothing to say the sign-in never happened.
    setError(null);
    try {
      const { response } = await throughGate(() => api.GET("/auth/status"));
      if (!response.ok) return void setError(NOT_REACHED);
    } catch {
      return void setError(NOT_REACHED);
    }
    // The other tabs wait until the page it comes back to has read who that was.
    leavingToSignIn();
    void loadFresh(`/auth/oidc/start/${encodeURIComponent(provider)}`);
  }
  function onSubmit(e: SubmitEvent) {
    e.preventDefault();
    void run((next) => (mode() === "password" ? login(username().trim(), password(), next) : tokenLogin(token(), next)));
  }

  return (
    <>
      <Show when={guest()}>
        <Button reads type="button" intent="action" size="md" class="w-full" loading={busy()} onClick={onGuest}>
          Sign in as guest
        </Button>
        <Show when={!anotherUser() && error()}>
          <div role="alert" class="alert alert-error alert-soft text-sm"><span>{error()}</span></div>
        </Show>
      </Show>
      <Show when={props.notice}>
        <div role="alert" class="alert alert-error alert-soft text-sm"><span>{props.notice}</span></div>
      </Show>
      <Show
        when={!guest() || anotherUser()}
        fallback={
          <button
            type="button"
            class="link self-center text-xs text-faint"
            onClick={() => {
              setAnotherUser(true);
              setError(null);
            }}
          >
            Sign in with another user
          </button>
        }
      >
        <Show when={ssoProvider()}>
          {(provider) => (
            <>
              <Button reads type="button" intent="action" size="md" class="w-full" describedBy={props.over ? "sso-leaves" : undefined} onClick={() => void onSso(provider())}>
                Sign in with SSO
              </Button>
              <Show when={props.over}>
                <p id="sso-leaves" class="-mt-2 text-xs text-[var(--og-warning-ink,var(--color-warning))]">SSO leaves this page. What you typed will be lost.</p>
              </Show>
              <div class="divider my-0 text-xs text-faint">or with a password</div>
            </>
          )}
        </Show>
        <form data-reads onSubmit={onSubmit} class="flex flex-col gap-3">
          <Show
            when={mode() === "password"}
            fallback={
              <div>
                <label class="eyebrow mb-1.5 block" for="login-token">Bearer token</label>
                <input
                  id="login-token"
                  type="password"
                  autocomplete="off"
                  class="input input-bordered w-full"
                  placeholder="ogp_…"
                  value={token()}
                  onInput={(e) => setTokenInput(e.currentTarget.value)}
                  disabled={busy()}
                  aria-required="true"
                />
              </div>
            }
          >
            <div>
              <label class="eyebrow mb-1.5 block" for="login-username">Username</label>
              <input
                id="login-username"
                type="text"
                autocomplete="username"
                class="input input-bordered w-full"
                placeholder="ops"
                value={username()}
                onInput={(e) => setUsername(e.currentTarget.value)}
                disabled={busy()}
                autofocus
                aria-required="true"
              />
            </div>
            <div>
              <label class="eyebrow mb-1.5 block" for="login-password">Password</label>
              <input
                id="login-password"
                type="password"
                autocomplete="current-password"
                class="input input-bordered w-full"
                value={password()}
                onInput={(e) => setPassword(e.currentTarget.value)}
                disabled={busy()}
                aria-required="true"
              />
            </div>
          </Show>
          <Show when={error()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{error()}</span></div>
          </Show>
          <Button reads type="submit" intent="action" size="md" class="w-full" loading={busy()} disabled={!canSubmit()}>
            {busy() ? "Signing in…" : "Sign in"}
          </Button>
        </form>
        <button
          type="button"
          class="link self-start text-xs text-faint"
          onClick={() => {
            setMode((m) => (m === "password" ? "token" : "password"));
            setError(null);
          }}
        >
          {mode() === "password" ? "Use a bearer token instead" : "Use a username and password"}
        </button>
      </Show>
    </>
  );
}
