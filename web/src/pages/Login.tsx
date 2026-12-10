import { Show, createSignal, createResource } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { useNavigate } from "../lib/base";
import { useGuestLogin, useLogin, useTokenLogin } from "../lib/auth";
import { resolveNext } from "../lib/next";
import { ssoErrorMessage } from "../lib/ssoErrors";
import { api } from "../api/client";
import { BrandMark, Wordmark } from "../components/Brand";
import Button from "../components/Button";

// Login signs in with a username + password (the default, session-cookie path) or,
// behind a toggle, a pasted bearer token. On success it lands at ?next= (a safe
// in-app path) or Home. Mounted outside the App shell, so it has a bare layout.
export default function Login() {
  const [params] = useSearchParams();
  const navigate = useNavigate();
  const login = useLogin();
  const tokenLogin = useTokenLogin();
  const guestLogin = useGuestLogin();

  const [mode, setMode] = createSignal<"password" | "token">("password");
  const [username, setUsername] = createSignal("");
  const [password, setPassword] = createSignal("");
  const [token, setTokenInput] = createSignal("");
  const [error, setError] = createSignal<string | null>(null);
  const [busy, setBusy] = createSignal(false);

  // Whether an owner exists yet: the bootstrap hint shows only before the first
  // owner is created. Default to true (and undefined while loading) so the hint
  // never flashes for an already-bootstrapped system.
  const [status] = createResource(async () => {
    const { data } = await api.GET("/auth/status");
    return { bootstrapped: data?.bootstrapped ?? true, sso: (data?.sso_providers ?? []) as string[], guest: data?.guest_enabled ?? false };
  });
  const bootstrapped = () => status()?.bootstrapped;
  // Single sign-on (#2362): a provider is configured, so the page offers it. The
  // button is a plain navigation: the server's start route sends the browser to
  // the provider, which sends it back to the callback; a refusal lands here
  // again with its code in ?sso_error=, shown as that code's fixed message.
  const ssoProvider = () => status()?.sso[0];
  const ssoError = () => ssoErrorMessage(params.sso_error);
  // Guest sign-in (#3226): on, the page offers one button that starts a
  // read-only session for the platform guest, with no password.
  const guest = () => status()?.guest === true;
  // With guest sign-in on, the account form waits behind a quiet link, so the
  // owner and everyone else can still sign in with their own accounts.
  const [anotherUser, setAnotherUser] = createSignal(false);

  // Resolve ?next= to a safe in-app path. The rule and its inverse live together
  // in lib/next, because they used to disagree: AuthGuard captured the query
  // string and this dropped it (#646).
  const next = (): string => resolveNext(params.next, window.location.origin);

  const canSubmit = () => (mode() === "password" ? !!username() && !!password() : !!token());

  async function onGuest() {
    setError(null);
    setBusy(true);
    try {
      const result = await guestLogin();
      if (!result.ok) {
        setError(result.message);
        return;
      }
      navigate(next(), { replace: true });
    } finally {
      setBusy(false);
    }
  }

  async function onSubmit(e: SubmitEvent) {
    e.preventDefault();
    setError(null);
    setBusy(true);
    try {
      const result = mode() === "password" ? await login(username().trim(), password()) : await tokenLogin(token());
      if (!result.ok) {
        setError(result.message);
        return;
      }
      navigate(next(), { replace: true });
    } finally {
      setBusy(false);
    }
  }

  return (
    <div class="flex flex-1 flex-col bg-base-100">
      <div class="flex flex-1 items-center justify-center px-6">
      <div class="card w-full max-w-sm border border-base-300 bg-base-200">
        <div class="card-body gap-4">
          <div>
            <div class="flex items-center gap-2.5">
              <BrandMark size={28} />
              <Wordmark class="text-xl" />
            </div>
            <p class="mt-1.5 text-sm text-muted">Sign in to the operator console.</p>
          </div>
          <Show when={guest()}>
            <Button type="button" intent="action" size="md" class="w-full" loading={busy()} onClick={onGuest}>
              Sign in as guest
            </Button>
            <Show when={!anotherUser() && error()}>
              <div role="alert" class="alert alert-error alert-soft text-sm"><span>{error()}</span></div>
            </Show>
          </Show>
          <Show when={ssoError()}>
            <div role="alert" class="alert alert-error alert-soft text-sm"><span>{ssoError()}</span></div>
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
                  <Button type="button" intent="action" size="md" class="w-full" onClick={() => window.location.assign(`/auth/oidc/start/${encodeURIComponent(provider())}`)}>
                    Sign in with SSO
                  </Button>
                  <div class="divider my-0 text-xs text-faint">or with a password</div>
                </>
              )}
            </Show>
            <form onSubmit={onSubmit} class="flex flex-col gap-3">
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
              <Button type="submit" intent="action" size="md" class="w-full" loading={busy()} disabled={!canSubmit()}>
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
          <Show when={bootstrapped() === false}>
            <p class="text-[11px] leading-relaxed text-faint">
              No account yet. Run <span class="font-data text-muted">omniglass bootstrap &lt;username&gt; --password &lt;password&gt;</span> on the server to create the first owner.
            </p>
          </Show>
        </div>
      </div>
      </div>
    </div>
  );
}
