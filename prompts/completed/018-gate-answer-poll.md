---
status: completed
summary: Added a daemon-side A2A gate-answer poll that answers non-operator worker permission gates through the shared answer guard, with a configurable allowlist, provenance logging, and fail-soft tests
execution_id: claude-wrapper-gate-poll-exec-018-gate-answer-poll
dark-factory-version: v0.201.1
created: "2026-12-06T09:00:00Z"
queued: "2026-12-06T15:36:00Z"
started: "2026-12-06T15:37:02Z"
completed: "2026-12-06T17:37:46Z"
---

# Answer a Parked A2A Worker Permission Gate Through the Answer Guard

<summary>
- A k8s A2A worker's permission request parks in the worker's own in-process registry and waits for a verdict on its `POST /permission` route.
- Nothing on the operator side answers it, so the worker's gated tool call waits on the worker's own turn deadline and then fails closed.
- This change makes the daemon poll each live worker's `GET /permission` and answer a pending item through the worker's `POST /permission`, by a fixed allowlist — but only for a tool the existing answer guard classifies as non-`operator`.
- Every answer is logged with the daemon's own identity, the tool and the verdict, so a reader can tell a real answer from a timeout.
- A tool the guard classifies `operator`, or one it cannot classify, is left pending — the poll never pre-empts an operator-tier gate.
- No new dependency or credential: it uses the routes the worker already serves, with the token the daemon already holds, through the one answer guard.
</summary>

<objective>
The daemon answers a parked A2A worker permission gate by polling each live worker's `GET /permission` and posting a verdict to its `POST /permission`, routed through the repo's single answer guard, so a gated worker's tool call completes instead of failing closed at its deadline.
</objective>

<context>
Read `README.md` for the build gate (`make precommit`) and the daemon's HTTP/MCP surface, then `docs/standing-grants.md` for the answer-path safety rules and `pkg/answer_tier_guard.go` for the guard every answer surface shares. (There is no `CLAUDE.md` in this repo.) This is a single Go module; run `make test` / `make precommit` at the repo root.

Read before changing anything:
- `pkg/a2a/worker.go` — the worker roster the daemon holds. `Agent` carries `A2AURL` and `Token`; `(*Manager).List()` (line ~482) is the accessor. ⚠️ `(*Client).ListWorkers` (`client.go:208`) lists the *controller's* workers and carries **no token** — it is NOT the roster the poll iterates.
- `pkg/a2a/client.go` — `CardURL` (line ~466) derives `scheme://host` from an `a2a_url`; `SendTurn` shows the token-authenticated call shape.
- `pkg/a2a/config.go` — the daemon config `Config` and its loader `readSupervisorConfig` (line ~104).
- `pkg/answer_tier_guard.go` — the ONE guard behind every answer surface; it calls `permission-tier.py` (claude-supervisor's script). Do not re-implement it; call it.
- `main.go` — flags and wiring (the existing loops at lines ~915, ~1198); start the poll here.
- The worker side is `bborbe/agent`'s `interactive` package, which this repo does **not** depend on (`go.mod`), so pin the wire shape in the test fixture: `GET /permission` returns `[{"id":"…","tool_name":"…","description":"…","input_preview":"…"}]` — the tag is `tool_name`, not `toolName`; `POST /permission` takes `{"id":"…","allow":<bool>,"message":"…"}` and returns 200, or 404 for an unknown id. Both routes are on the same listener as `/a2a`, behind the same bearer token. Do not modify that library.
</context>

<requirements>
1. **Add a gate-answer poll.** A new component at `pkg/a2a_gate_poll.go` in the ROOT `pkg` package — NOT `pkg/a2a` (`pkg/roster_mcp.go:22` imports `pkg/a2a`, so the reverse is an import cycle). Take `*a2a.Manager` (its `Config` carries the allowlist) and a `PermissionTierGuard` as constructor parameters. It runs on a `time.NewTicker` at `const gatePollInterval = 5 * time.Second`. For each agent from `Manager.List()` whose `State != "stopped"` and `A2AURL != ""`, do `GET {origin}/permission` where `origin = u.Scheme + "://" + u.Host` from `url.Parse(agent.A2AURL)` — NOT `CardURL`, which appends `AgentCardPath` — with the worker's bearer token. Parse the `tool_name`-tagged JSON.

2. **Answer only through the answer guard, and only non-operator.** Do NOT invoke `permission-tier.py` yourself and do NOT parse its `tier` output — that is the re-derivation the repo forbids. Build a `*Question{Kind: AnswerKindPermission, ToolName: item.ToolName, Input: parsed}` and call `guard.Refusal(ctx, q, "")` on the guard passed in from `main.go` (`permissionTierGuard()`, `main.go:462`) — the ONE construction of the probe, the same call `pkg/standing_grant.go:216` makes. Do NOT build a second `PermissionTierGuard{...}` literal. It returns `""` when the item is safe for a non-operator answer, and a non-empty refusal string otherwise (operator tier, unknown tier, unwired probe, non-zero exit, unparseable output).
   - `parsed` is `item.InputPreview` unmarshalled into `map[string]any`. The guard passes it to the probe as `--input -` on stdin. `permission-tier.py` requires `--input`; a tool-name-only call classifies an empty input and returns `manager` for a real operator-tier `NotebookEdit` (settings/secret path), `Skill: nuke-deploy prod`, or `mcp__*` call.
   - `Refusal(...) == ""` and the tool is in `GateAnswerAllowlist` → `POST /permission` with `{"id": "<item.ID>", "allow": true, "message": "allowlisted by claude-wrapper"}`.
   - `Refusal(...) == ""` and the tool is **not** in the allowlist → `POST /permission` with `{"id": "<item.ID>", "allow": false, "message": "not on the claude-wrapper gate allowlist"}`.
   - `Refusal(...) != ""`, OR `item.InputPreview` does not unmarshal as a JSON object (it is truncated at 512 bytes — `agent/claude/claude-session.go:436-441`) → **post nothing**; leave the item pending. Fail closed on an input you cannot classify faithfully.

3. **The allowlist is a config array, default empty.** Add `GateAnswerAllowlist []string` to `pkg/a2a.Config` and read it in `readSupervisorConfig` (add the key to its anonymous file struct). Keep the interval a fixed `const gatePollInterval` (requirement 1) — no config knob. An empty allowlist means every non-operator item is denied; the operator sets `gateAnswerAllowlist: ["NotebookEdit"]` in their own config file. **Do NOT edit `~/.config/claude-supervisor/config.json`** — it is operator state outside this repo; document the key in `README.md` instead.

4. **Log every answer with provenance.** After a successful `POST`, write one line via `log.Printf`: `gate-answered item=<id> daemon=claude-wrapper-<pid> tool=<name> allow=<bool>` (the `daemon=` value is `os.Getpid()`; `allow=<bool>` distinguishes a real deny from the worker's own fail-closed expiry).

5. **Fail soft, never wedge.** A worker with no `A2AURL`, a `GET`/`POST` error, a 404 for an item, or a tier probe failure is skipped and logged at `log.Printf` (this package has no debug level); a per-item skip must never stop the tick or crash the daemon. Bound each HTTP request with a 5 s timeout; the ticker must not let a slow tick overlap the next.

6. **Wire it into `main.go`.** Start the poll after the roster and config are available, and stop it on context cancellation, alongside the existing background loops.

7. **Tests (Ginkgo/Gomega, internal `package pkg`, as `pkg/answer_tier_guard_test.go` does).** Inject a fake `ScriptRunner` (model: `fakeScriptRunner` in `pkg/open_tab_test.go`) — the real `permission-tier.py` is not mounted in the container, so a real probe refuses everything and the allow/deny cases would go red. Use a real `httptest` worker server: (a) a `tool_name` on the allowlist and a fake tier `manager` → the poll POSTs `allow:true`; (b) a `tool_name` off the list and tier `manager` → POSTs `allow:false`; (c) a `tool_name` the fake tier probe classifies `operator` → **no** POST (item stays pending); (d) a worker whose server is gone → skipped without error; (e) the fake `ScriptRunner` must record `--input -` and a stdin equal to the item's `input_preview` JSON — assert this for (a) and (c), so a tool-name-only call cannot pass; (f) an item whose `input_preview` is unparseable (or empty) → no POST. Assert the received POST body (`id`/`allow`/`message`) and the emitted `gate-answered … tool=<name> allow=<bool>` line for (a) and (b).

8. **Add one bullet under `## Unreleased` in `CHANGELOG.md`** (create the heading above the top `## vX.Y.Z` if absent) describing the A2A gate-answer poll.

9. **Before finishing, re-run `<verification>` and confirm every command passes; then walk each `<summary>` bullet and each numbered requirement above against the change, and state in your final message which check covers each one.**
</requirements>

<constraints>
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass; `make precommit` must be green at the repo root.
- Do NOT modify `github.com/bborbe/agent` — the `/permission` routes already exist there; this is a daemon-side client only.
- Do NOT introduce a new credential: reuse each worker's existing bearer token from the roster.
- The new poll must **share** the existing answer-safety gate (`permission-tier.py` / `pkg/answer_tier_guard.go`), not bypass or re-implement it.
- Do not change the spawn, list, stop or `set_agent_permission_mode` behaviour.
- Match the file's error style: `errors.Wrapf(ctx, err, ...)` from `github.com/bborbe/errors`, never `fmt.Errorf`, never a bare `return err`.
</constraints>

<verification>
Run `make precommit` at the repo root — it must pass (`tidy`, `format`, `lint`, `test`).

Then confirm the poll landed:

```
grep -rn 'gate-answered' pkg/ | head          # the log line exists
grep -rn 'GateAnswerAllowlist' pkg/ | head    # the config key exists
grep -rn '/permission' pkg/ | head            # the client hits the route
grep -rn 'permission-tier' pkg/ | head        # the poll routes through the guard
```

Each grep must return ≥ 1 line, and the `make precommit` test run must include the allow, deny, operator-tier-pending and gone-worker cases.
</verification>
