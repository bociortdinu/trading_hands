// Testable Go-launch helpers for launcher.mjs. Extracted so the failure modes have unit tests:
// the old launcher hardcoded a stale /tmp Go path and wrote the XTB ticket to fd 3 with no error
// handler, so a missing/dead Go process produced an EPIPE / Unhandled 'error' crash that masked
// the real cause (and only AFTER the browser had already consumed a one-time XTB ticket).

import { spawn as realSpawn, spawnSync as realSpawnSync } from 'node:child_process';

/**
 * Resolve the Go binary and VALIDATE it before anything irreversible (browser login, XTB ticket).
 * GO_BINARY if set, else `go` from PATH. Throws a clear error if Go can't run `go version`.
 */
export function resolveGoBinary(env = process.env, spawnSyncImpl = realSpawnSync) {
  const candidate = env.GO_BINARY || 'go';
  const res = spawnSyncImpl(candidate, ['version'], { encoding: 'utf8' });
  if (res.error || res.status !== 0) {
    const why = res.error ? res.error.message : `exited with status ${res.status}`;
    throw new Error(
      `Go binary "${candidate}" is not usable (${why}). ` +
      `Set GO_BINARY to a working go, or install Go on PATH (e.g. GO_BINARY="$(command -v go)").`);
  }
  return candidate;
}

/**
 * Spawn Go and hand it the XTB ticket over fd 3, ROBUSTLY:
 *  - write the ticket ONLY after the child actually 'spawn'ed (not before);
 *  - attach an 'error' handler to the fd-3 pipe so a child that died produces a CLEAR error,
 *    not an unhandled 'error' event that crashes Node and hides the cause;
 *  - surface a child 'error' (e.g. ENOENT) as a rejection.
 * Resolves with the child's exit code.
 */
export function spawnGoWithTicket({ goBinary, args, cwd, env, ticket, spawnImpl = realSpawn }) {
  return new Promise((resolve, reject) => {
    const child = spawnImpl(goBinary, args, {
      cwd, env, stdio: ['inherit', 'inherit', 'inherit', 'pipe'],
    });
    let settled = false;
    const fail = (err) => { if (!settled) { settled = true; reject(err); } };

    child.once('error', (err) => fail(new Error(`Go process failed to start: ${err.message}`)));
    const pipe = child.stdio && child.stdio[3];
    if (pipe) {
      pipe.on('error', (err) =>
        fail(new Error(`ticket pipe error (Go exited before reading the ticket?): ${err.message}`)));
    }
    child.once('spawn', () => {
      if (!pipe) return fail(new Error('Go child has no fd-3 pipe for the ticket'));
      try { pipe.end(ticket); } catch (err) { fail(new Error(`failed to write ticket: ${err.message}`)); }
    });
    child.once('exit', (code) => { if (!settled) { settled = true; resolve(code ?? 1); } });
  });
}
