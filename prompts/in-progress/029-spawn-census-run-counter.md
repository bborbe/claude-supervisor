---
status: approved
created: "2026-12-12T11:26:26Z"
queued: "2026-12-12T11:26:26Z"
cancelled: "2026-12-12T11:27:26Z"
---

# Count the spawn-cap census runs so its decode cost can be quoted per run

<summary>
- The spawn-cap census decodes the whole spawn ledger on every run
- Its allocation cost is only comparable across fleets when quoted PER RUN, because the same code allocates far more on a 30-child fleet than on a 10-child one
- This prompt adds a counter that increments once per census run
- The counter is published on the daemon's existing loopback-only debug surface
- Nothing about the census's behaviour, cost or output changes
- Existing tests continue to pass unchanged
- The counter is instrumentation only: it is not a cache, a limit or a decision
</summary>

<objective>
Expose how many times the spawn-cap census has run, so an allocation profile's read-ledger figure can be divided by the runs that produced it — turning an absolute MB number, which swings with fleet size, into a load-independent cost per run.
</objective>

<context>
Read `CLAUDE.md` for the repo's architecture and operational rules.

The census lives in `pkg/spawn_limits.go`: `census` calls `readRegistry`, `readLedger`, `readHeartbeats` and `readChildren`. `readLedger` decodes the whole spawn ledger on every call, so one census run pays exactly one whole-ledger decode.

The debug surface is `pkg/handler/pprof.go` — `RegisterPprofIfLoopback` mounts the pprof endpoints on the mux only when `IsLoopbackListen` proves the listen address is loopback. Read that file: its comments explain why the gate is fail-closed and why both the mounted and skipped branches log. `README.md` § the wrapper's loopback requirement is the reason the gate exists: the API is unauthenticated, so it must not be reachable off-host.

For doc-comment style and the "why, not what" tone, see `pkg/ledger_identity.go` (the `LedgerIdentity` type) and `~/.claude/plugins/marketplaces/coding/docs/go-doc-best-practices.md`.

For what the repo's Go gate enforces, see `~/.claude/plugins/marketplaces/coding/docs/go-precommit.md`.
</context>

<requirements>
1. Add a counter named `spawn_census_runs` published through the standard library's `expvar` package. Declare it once at package level in a new file `pkg/spawn_census_count.go`, in package `pkg`, carrying the repo's BSD license header (`// Copyright (c) 2026 Benjamin Borbe All rights reserved.` and the two following lines, exactly as in `pkg/ledger_identity.go`). Add a short unexported helper that increments it by one. Do not add a separate private counter: the published `expvar.Int` is the only store, so what the test reads is what production publishes. Follow the doc-comment style of `pkg/ledger_identity.go`: state what the counter is for and why a load-independent divisor is needed, not just what it does. The doc comment must say the unit is a **census run** — not a spawn-cap check — because `CheckManager` runs the census twice per check (`countManagersByKind` and `countWorkersByMode`) and `LiveCountSource` runs it once per tick.

2. Increment the counter at the TOP of `census` in `pkg/spawn_limits.go` — before any reader runs, not on a success path. A run whose liveness read failed still paid the decode it is being measured for, so a counter placed after the error return would under-count exactly the runs that matter.

3. Mount `expvar.Handler()` at the path `/debug/vars` inside `RegisterPprofIfLoopback`, in `pkg/handler/pprof.go`, on the same loopback-only branch as the pprof endpoints. Do NOT mount it unconditionally and do NOT add a second gate: the debug surface must keep its single fail-closed decision. Extend the function's existing log line or add one in the same style so the mounted branch stays diagnosable. Add a one-line comment recording that importing `expvar` also registers `/debug/vars` on `http.DefaultServeMux` — inert today because the daemon serves its own mux, and the comment is what stops a future change from serving `DefaultServeMux` and exposing the surface unguarded.

4. Update the doc comments that this change makes false. `RegisterPprofIfLoopback`'s comment says the function "mounts the net/http/pprof endpoints" and that "The five paths registered here are the same ones net/http/pprof registers" — both false once `/debug/vars` is mounted on the same branch. `IsLoopbackListen`'s comment calls the gate "the gate on mounting the pprof endpoints", now also narrower than the truth. Correct both in place; do not delete their existing rationale.

5. Add a spec in `pkg/spawn_census_count_test.go`, in package `pkg` (in-package, so the unexported helper is reachable), using qualified `ginkgo` / `gomega` like `pkg/spawn_limits_test.go` — the package's suite is `TestPkg` in `pkg/pkg_suite_test.go`, and an external `pkg_test` file cannot see the helper:
   - calling the increment helper once raises the accessor by exactly 1
   - the counter is registered under the name `spawn_census_runs` — read it back through `expvar.Get("spawn_census_runs")`, assert it is non-nil (so a rename that silently changes the published name fails), type-assert it to `*expvar.Int`, and assert that after one increment its `Value()` has risen by exactly 1 — so an implementation that increments a private integer while publishing a separate, never-incremented `expvar.Int` fails

6. Add a spec in `pkg/handler/pprof_test.go` (package `handler_test`, beside the existing pprof specs) covering the mount gate: build a mux, call `RegisterPprofIfLoopback` with a loopback address and assert `/debug/vars` is served (a request returns 200; do not assert the counter body, since the expvar registry belongs to package `pkg` and this is a different test binary), and with a non-loopback address assert it is not served (a request returns 404).

7. The `## Unreleased` section in `CHANGELOG.md` **already exists** and carries one `perf:` bullet naming this counter and the `/debug/vars` mount. Leave it in place and do not duplicate it. If it is missing, add the heading immediately above the top released heading with the same `perf:` bullet — a bullet folded under a released heading is exactly what `scripts/check-changelog.py` refuses, and the release watcher (`release.yml`) cuts a release on every merge (dark-factory's own `autoRelease` is off).

8. Before finishing, re-run `<verification>` and confirm it passes; walk each numbered requirement above against the change.
</requirements>

<constraints>
- Do NOT commit — dark-factory handles git
- Existing tests must still pass
- Do not change the census's behaviour: same readers, same order, same error handling, same returned value
- Do not cache, memoise or short-circuit anything — this is instrumentation only
- Do not move the loopback gate, weaken it, or expose `/debug/vars` on a non-loopback listener
- Do not add a Prometheus dependency and do not introduce a `client_golang` registry: `expvar` is in the standard library, and this counter is read once by dividing a pprof allocation figure. The repo's existing Prometheus path — `pkg/sessioncensus/push.go`, a hand-built exposition body pushed to the pushgateway — is for the session census and is not the shape this counter needs.
- Keep the counter a plain monotonic total; do not reset it and do not add labels
</constraints>

<verification>
make precommit-go && make check-changelog
</verification>
