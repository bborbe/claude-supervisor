// The inner command of a tab spawn — the shape `commands/open.md` § 3.1 and
// `docs/fleet-surface.md` § Spawn a worker both carry, in its `bash -lc` form.
//
// It lives in its own module for one reason: the shape has now been got wrong SIX times,
// and the sixth was found by a review of the change that fixed the other five. A string
// built inline in `supervisor.mjs` cannot be asserted on — importing that module starts an
// MCP server — so the defect could only be caught by reading it. Here it can be tested.
//
// ⚠️ **NO `exec`.** `exec "<launcher>"` replaces the pane's shell with the launcher, so no
// process is left to `waitpid` and the session's exit status stops existing by
// construction — `137` is a value only a *parent* can read.
//
// ⚠️ The Python exit-record observer (`session-exit-record.py`) is retired and the wrapper
// records exits itself, so the inner command carries no exit trap, start marker or observer.

import { shellEnvExports, shellQuote } from './spawn-mode.mjs'

/**
 * Build the `bash -lc` script for a tab spawn.
 *
 * `env` is exported before the `cd` so the exports survive the login shell's profile files.
 */
export function tabSpawnInner({ cwd, launcher, tabName, prompt, env }) {
  // ⚠️ **The `&&` must guard the LAUNCHER.** A failed `cd` must abort before the launcher
  // runs, or the worker starts in wezterm's mux-server cwd (typically `$HOME`) while the
  // tab title and the ledger name the requested one — the silent wrong-directory spawn
  // `spawn-cwd.mjs` refuses by design. The test below runs a real shell to pin it.
  return (
    `${shellEnvExports(env)}cd ${shellQuote(cwd)} && ` +
    `${launcher} -n ${shellQuote(tabName)} ${shellQuote(prompt)}`
  )
}
