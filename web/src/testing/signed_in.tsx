import { Show, type ParentComponent } from "solid-js";
import { useMe } from "../lib/auth";

// The app's AuthGuard holds every page back until /auth/me has answered, so a
// page can read who the caller is on its first render. A test that serves
// /auth/me wraps the page in this to get the same order.
export const SignedIn: ParentComponent = (props) => {
  const me = useMe();
  return <Show when={!me.isPending}>{props.children}</Show>;
};
