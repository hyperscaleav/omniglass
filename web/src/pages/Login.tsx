import { Show } from "solid-js";
import { useSearchParams } from "@solidjs/router";
import { useNavigate, withBase } from "../lib/base";
import { resolveNext } from "../lib/next";
import { ssoErrorMessage } from "../lib/ssoErrors";
import { useAuthStatus } from "../lib/authStatus";
import { BrandMark, Wordmark } from "../components/Brand";
import SignInForm from "../components/SignInForm";

// Login is the sign-in page: the ways in (SignInForm) on their own bare layout,
// mounted outside the App shell. On success it lands at ?next= (a safe in-app
// path) or Home.
export default function Login() {
  const [params] = useSearchParams();
  const navigate = useNavigate();

  // Whether an owner exists yet: the bootstrap hint shows only before the first
  // owner is created. Default to true (and undefined while loading) so the hint
  // never flashes for an already-bootstrapped system.
  const status = useAuthStatus();
  const bootstrapped = () => status.data?.bootstrapped;
  // A refused single sign-on lands here with its code in ?sso_error=, shown as
  // that code's fixed message.
  const ssoError = () => ssoErrorMessage(params.sso_error);

  // Resolve ?next= to a safe in-app path. The rule and its inverse live together
  // in lib/next, because they used to disagree: AuthGuard captured the query
  // string and this dropped it (#646).
  const next = (): string => resolveNext(params.next, window.location.origin);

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
          <SignInForm notice={ssoError()} next={() => withBase(next())} onSignedIn={() => navigate(next(), { replace: true })} />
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
