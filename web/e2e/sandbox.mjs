// Driving a console that runs in the sandbox (`omniglass lab sandbox`, #3945).
// The code in there is not trusted, so what a script runs on its behalf runs in
// the container, and the browser that opens its console can reach the console
// and nothing else. LAB_SANDBOX and LAB_SANDBOX_USER, from the sandbox's ready
// file, turn both on; without them, both are as for any lab.
import { spawnSync } from 'node:child_process';
import { dirname, join } from 'node:path';

// How long a cli step's command may run.
export const CLI_TIMEOUT = 30_000;

/** The command a cli step's `run` becomes: in the sandbox when there is one,
 * else on this host with the repo's freshly built bin/ first on PATH. The
 * script's text is one argument to a shell in the container, never read by a
 * shell here.
 * @param {string} base @param {string} cmd @param {Record<string, string | undefined>} env
 * @returns {{ file: string, args: string[], env: Record<string, string | undefined> }} */
export function cliCommand(base, cmd, env) {
  // Its errors fold in for the whole of it, not only its last command.
  const run = ['-c', `exec 2>&1\n${cmd}`];
  // OG_CLI_TOKEN is the person's own, when the script plays as someone who is not
  // the owner (#3944); the script's setup keeps the owner's.
  const vars = { ...env, OMNIGLASS_TOKEN: env.OG_CLI_TOKEN ?? env.OG_TOKEN ?? '', NO_COLOR: '1' };
  if (env.LAB_SANDBOX) {
    // The server's address inside is the container's own setting. A command that
    // hangs is ended in there: ending docker exec would leave it running.
    const user = env.LAB_SANDBOX_USER;
    if (!user) throw new Error('LAB_SANDBOX is set without LAB_SANDBOX_USER: source the whole ready file');
    const flags = ['--user', user, '--env', 'OMNIGLASS_TOKEN', '--env', 'NO_COLOR'];
    return { file: 'docker', args: ['exec', ...flags, env.LAB_SANDBOX, 'timeout', String(CLI_TIMEOUT / 1000), 'sh', ...run], env: vars };
  }
  const bin = join(dirname(new URL(import.meta.url).pathname), '..', '..', 'bin');
  return { file: 'sh', args: run, env: { ...vars, PATH: `${bin}:${env.PATH ?? ''}`, OMNIGLASS_SERVER: base } };
}

/** Runs a cli step's command against the lab, its errors folded into what it
 * shows. @param {string} base @param {string} cmd @returns {{ code: number, text: string }} */
export function runCli(base, cmd) {
  const c = cliCommand(base, cmd, process.env);
  const r = spawnSync(c.file, c.args, { encoding: 'utf8', timeout: CLI_TIMEOUT + 5_000, env: c.env });
  if (r.error) return { code: 1, text: String(r.error.message) };
  return { code: r.status ?? 1, text: String(r.stdout ?? '') + (c.file === 'docker' ? String(r.stderr ?? '') : '') };
}

/** The fetch a script's setup calls the console with: a sandbox's may not send
 * it on to an address only this machine can reach.
 * @param {Record<string, string | undefined>} env @returns {typeof fetch} */
export function consoleFetch(env) {
  return env.LAB_SANDBOX ? (url, init) => fetch(url, { ...init, redirect: 'error' }) : fetch;
}

/** Playwright launch options for a browser that opens the console at base: for
 * a sandbox, every request but the console's own goes to a proxy that is not
 * there, and no name is looked up.
 * @param {string} base @param {Record<string, string | undefined>} env
 * @returns {import('@playwright/test').LaunchOptions} */
export function browserOptions(base, env) {
  if (!env.LAB_SANDBOX) return {};
  const { host, hostname } = new URL(base);
  return {
    // Chromium's own sandbox around each page, where the machine allows it.
    ...(env.OG_CHROMIUM_SANDBOX === '1' ? { chromiumSandbox: true } : {}),
    // Chromium sends loopback straight unless told not to.
    proxy: { server: 'http://127.0.0.1:9', bypass: `<-loopback>,${host}` },
    args: [`--host-resolver-rules=MAP * ~NOTFOUND, EXCLUDE ${hostname}`, '--force-webrtc-ip-handling-policy=disable_non_proxied_udp'],
  };
}
