import { useNavigate as useRouterNavigate, type NavigateOptions } from "@solidjs/router";

// BASE is where the console is served: /web in the app (vite.config.ts's
// base), nothing in a test. The router is mounted under it, and a path that
// starts with "/" is a full path to it (#3446): a link or a navigation to a
// console page goes through withBase, which puts BASE in front.
export const BASE = import.meta.env.BASE_URL.replace(/\/$/, "");

// withBase turns a console path ("/systems/x") into the document path a link or a
// navigation needs ("/web/systems/x"). Anything else (a relative path, "?q",
// another origin) passes through.
// withBase("/") is the base itself ("/web"), as router 1 wrote the home link.
export function withBase(path: string): string {
  if (path === "/" && BASE) return BASE;
  return path.startsWith("/") && !path.startsWith("//") && !(BASE && (path === BASE || path.startsWith(`${BASE}/`))) ? BASE + path : path;
}

// useNavigate is the router's navigate with BASE in front of a console path,
// so navigate("/systems") lands on /web/systems as it did under router 1,
// whose base was added to every path. Every page navigates through it.
export function useNavigate(): (to: string, options?: Partial<NavigateOptions>) => void {
  const navigate = useRouterNavigate();
  return (to, options) => navigate(withBase(to), options);
}
