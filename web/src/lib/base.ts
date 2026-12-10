// BASE is where the console is served: /web in the app (vite.config.ts's
// base), nothing in a test. The router is mounted under it, and a path that
// starts with "/" is a full path to it (#3446): a link or a navigation to a
// console page goes through href, which puts BASE in front.
export const BASE = import.meta.env.BASE_URL.replace(/\/$/, "");

// href turns a console path ("/systems/x") into the document path a link or a
// navigation needs ("/web/systems/x"). Anything else (a relative path, "?q",
// another origin) passes through.
export function href(path: string): string {
  return path.startsWith("/") && !path.startsWith("//") && !(BASE && (path === BASE || path.startsWith(`${BASE}/`))) ? BASE + path : path;
}
