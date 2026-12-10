---
status: executing
spec: [008-session-census-tick]
execution_id: claude-supervisor-census-exec-020-spec-008-session-classification
dark-factory-version: v0.201.3
created: "2026-12-09T18:45:10Z"
queued: "2026-12-09T22:17:27Z"
started: "2026-12-10T11:52:33Z"
completed: "2026-12-10T11:51:15Z"
lastFailReason: 'setup workflow: git fetch origin: fetch from origin: fatal: unable to access ''/Users/bborbe/.gitconfig'': Operation not permitted: git fetch origin failed: exit status 128'
---

# Session classification sources: registry entrypoint, anchor pages, derived kind

<summary>
- The session registry's own `entrypoint` field becomes readable in Go, so a session's mode comes from the daemon's process view rather than from a shell probe
- A manager is recognised by its registry name against the goal and topic pages the index already holds, and by a goal/topic anchor page — never by the presence of an anchor alone
- An anchor page supplies a task's `role` and `mode`, so `role` and `task_mode` are read in-process
- A manager found on a headless session is classified `invalid` and counted, instead of being exported as a legitimate label
- One snapshot call produces every session the census needs, plus the source-side counts the log line prints
- A read that fails for one kind degrades to a marked partial snapshot instead of failing the run or reporting zero sessions
</summary>

<objective>
Give `pkg/sessioncensus` its input side: a reader over Claude Code's session registry that carries `entrypoint`, a reader over the vault index that resolves each session's anchor page and the set of manager-name subjects, and one snapshot call that assembles the classification inputs. Then prove, through the renderer, that the documented enum matrix holds end to end — including the manager-on-a-headless-session case.
</objective>

<context>
Prompt 1 created `pkg/sessioncensus` with `Classify`, `ManagerNameResolves`, `Census`, `Fleet` and `Render`. Read those files first; this prompt adds no new classification rule — it supplies the facts `Classify` consumes.

Files to read before changing anything:
- `pkg/session_registry.go` — `SessionRegistry` (`Live`, `Entries`, `Status`, `Cwd`, `Named`, `NamesForSession`), `RegistryEntry`, and the unexported `registryFile` it is converted from. **`RegistryEntry(entry)` is a struct conversion**, so both types must keep identical field names, types and order; a field added to one only is a compile error.
- `pkg/vaultapi_client.go` — `VaultAPIClient`, `VaultAPIRow` (note `SessionID` is the page's `claude_session_id`, and `Role` / `Mode` / `Phase` are served on the list projection).
- `pkg/session_anchor.go` — the repo's existing anchor notion, and why an empty anchor set must never be reported as "nothing anchors anything".
- `pkg/sweepgate/config.go` — the `Now libtime.CurrentDateTimeGetter` field convention and the `Config`/`WithDefaults` shape.
- `pkg/sessioncensus/render.go`, `pkg/sessioncensus/session.go` — what this prompt feeds.

Coding guides (in container):
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-testing-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-error-wrapping-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-package-layout-guide.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/go-time-injection.md`
- `/home/node/.claude/plugins/marketplaces/coding/docs/changelog-guide.md`
</context>

<requirements>
1. **`pkg/session_registry.go` — carry `entrypoint`.**
   Add `Entrypoint string` to BOTH `registryFile` (tag `json:"entrypoint"`) and `RegistryEntry` (no tag), appended after `Name` in each, so the existing `RegistryEntry(entry)` conversion still compiles and stays field-for-field identical. Doc-comment it on `RegistryEntry`:
   `// Entrypoint is the CLI entrypoint the session registered under — "cli" for an interactive tab, "sdk-cli" for a headless session, empty when the entry is older than the field.`
   Do not change `Live`, `Entries` or any other method: they copy the whole struct already.

2. **`pkg/sessioncensus/source.go` — the snapshot.**
   ```go
   // LiveRegistry is the narrow half of pkg.SessionRegistry the census reads. A
   // narrow interface so a test can answer one live session without implementing
   // five methods it never calls.
   type LiveRegistry interface {
       Live(ctx context.Context) ([]pkg.RegistryEntry, error)
   }

   // IndexReader is the narrow half of pkg.VaultAPIClient the census reads.
   IndexReader interface {
       ListAll(ctx context.Context, kind string) ([]pkg.VaultAPIRow, error)
   }

   // Stats are the source-side counts the log line's stats slot prints and the
   // census value cannot derive.
   type Stats struct {
       // Anchored is how many live sessions resolved to an anchor page.
       Anchored int
       // Subjects is how many goal and topic pages the manager-name rule had to
       // resolve against.
       Subjects int
   }

   // Snapshot is one read of every source.
   type Snapshot struct {
       Sessions []Input
       Subjects map[string]bool
       Stats    Stats
       // Now is the injected clock's instant, read once by Source.Snapshot.
       // CensusOf copies it into Census.Now, so the value carries the clock
       // reading instead of reaching for a clock of its own.
       Now time.Time
       // Notes name the reads that degraded. Non-empty means the run is partial.
       Notes []string
   }

   // Source reads the registry and the vault index.
   type Source struct {
       Registry LiveRegistry
       Index    IndexReader
       Now      libtime.CurrentDateTimeGetter
   }

   // Snapshot assembles the classification inputs. See requirement 3.
   func (s Source) Snapshot(ctx context.Context) (Snapshot, error)

   // CensusOf classifies every input and fills the census value. tokens is the
   // per-session output-token count; a nil map leaves every count at zero.
   func CensusOf(snap Snapshot, tokens map[string]int) Census
   ```
   `CensusOf` sets `Sessions` (one `Classify` per input, in input order), `Now` from `snap.Now` — the instant `Source.Snapshot` read from the injected clock, because `CensusOf` takes no clock and `time.Now()` is a defect — `Partial: len(snap.Notes) > 0` and `PartialReason` as `strings.Join(snap.Notes, "; ")`. It leaves `Fleet`, `FleetUntimed`, `FleetErr` and `Kills` zero — the caller fills them.

3. **`Source.Snapshot` — order and degradation, exactly.**
   a. `entries, err := s.Registry.Live(ctx)`; on error return the error wrapped (`errors.Wrapf(ctx, err, "read the live session registry")`). A failed registry read is NEVER an empty session list: the caller marks the run failed, and an empty list would read as "no sessions".
   b. Read the index for `"topic"`, `"goal"`, `"task"`, in that order. For each kind, `rows, err := s.Index.ListAll(ctx, kind)`; on error append `"<kind> index unavailable: <err>"` to `Notes` and continue with the kinds that answered — a failed task list costs task anchors, not the manager names.
   c. `Subjects` = every `topic` and `goal` row's `Title`, lower-cased and whitespace-trimmed, as a set. `Stats.Subjects = len(Subjects)`. (Titles are the page basenames, which is what `ManagerNameResolves` compares against.)
   d. Anchor map: `map[string]pkg.VaultAPIRow` keyed by `row.SessionID` (skip an empty `SessionID`). A `goal` or `topic` row **outranks** a `task` row for the same id, and within a kind the first row wins. Convert the winner to `Anchor{PageType: kind, Role: row.Role, Mode: row.Mode}`. `Stats.Anchored` counts inputs whose anchor is non-nil.
   e. One `Input` per live entry: `SessionID`, `Name`, `Entrypoint` from the entry, `Anchor` from the map, `OutputTokens: 0`. `Notes` is sorted so the same failure produces the same `PartialReason` string twice.
   f. **A cancelled index read still yields a snapshot.** If `ctx` ends during steps b–e, assemble every input with a nil anchor, append `"index read did not finish: <err>"` to `Notes`, and return that snapshot TOGETHER with the context error. The caller pushes a marked partial from it; a `Snapshot` that returned nothing on a deadline would turn a slow vault read into a missed push, which is the failure this change exists to remove.

   The returned value always carries `Now: s.Now.Now().Time()` — the injected clock, read once per snapshot and never re-read downstream.

4. **Tests — `pkg/sessioncensus/source_test.go`.** The `Describe` texts are grepped by the spec's verification; use them verbatim.
   - `Describe("entrypoint: the registry entry decides the mode", …)` — a fake `LiveRegistry` returning four entries (`cli`, `sdk-cli`, absent, `tmux`); render the census and assert the four `claude_sessions` mode labels `interactive`, `headless`, `headless`, `invalid`, and `claude_session_census_defaulted_sessions{axis="mode"} 1` and `invalid_sessions{reason="entrypoint"} 1`.
   - `Describe("manager-headless: a manager on an sdk-cli session is invalid", …)` — one entry with `Entrypoint: "sdk-cli"` and `Name: "Fleet Manager"`, no anchor; render and assert BOTH: the label line `claude_sessions{kind="invalid",mode="headless",role="manager",task_mode="unknown"} 1` and `claude_session_census_invalid_sessions{reason="manager_headless"} 1`. This is AC3. Add a second `It` where the same session arrives with `Entrypoint: "cli"`: it must render `kind="manager"` and `invalid_sessions{reason="manager_headless"} 0`.
   - `Describe("anchor: a page supplies role and task_mode", …)` — a fake index with a goal titled `Ship It`, a topic titled `Ops`, a task page whose `SessionID` names a live session with `Role: "agent"`, `Mode: "headless"`, and a second task page for the same session id with `Role: "human"` (the first task row must win); assert the rendered labels and that a goal-anchored session carrying `Entrypoint: "cli"` renders `kind="manager",role="manager"` (a goal anchor on an `sdk-cli` entrypoint is the invalid case, not this one).
   - `Describe("snapshot: one kind failing degrades, never empties", …)` — a fake index that errors for `"task"` only; `Snapshot` returns no error, `Notes` names the task index, and the manager subjects are still present. A fake index that errors for all three kinds returns no error either, and every session classifies with `DefaultedKind` — assert the payload still carries `claude_sessions_total` equal to the live count, so a failed index never reads as an empty fleet.
   - `Describe("registry: an unreadable registry is an error", …)` — a fake registry returning an error makes `Snapshot` return an error and `CensusOf` never run.
   - `Describe("registry: the on-disk entrypoint key is read", …)` — write a REAL registry JSON file into `ginkgo.GinkgoT().TempDir()` in the layout `pkg/session_registry.go` reads (copy its file name and its required fields from that file), carrying `"entrypoint": "sdk-cli"`; point the registry at that directory through the same `pkg.NewSessionRegistry` constructor the tick wiring uses, and assert `Live` / `Entries` returns the entry with `Entrypoint == "sdk-cli"`. This pins the on-disk key name: a struct-tag typo (`entrypoint` vs `entry_point`) reads every mode as absent and silently defaults it to `headless`, and no in-Go fixture can catch that because its inputs are built as structs.

5. **`CHANGELOG.md`.** Add one bullet under the existing `## Unreleased` heading:
   `- feat: pkg/sessioncensus reads each live session's entrypoint, anchor page and manager name in-process, and classifies a headless manager as invalid`
   Never edit a released section.

6. **Self-check before finishing.** Re-run `<verification>`; walk requirements 1–6; confirm no `time.Now()` in the package outside a doc comment and that `pkg/session_registry.go`'s two structs are still field-for-field identical.
</requirements>

<constraints>
- `role` is one of `manager`, `agent`, `human`; any other task value (e.g. `operator`) folds to `unknown`. `task_mode` folds `non_interactive` to `headless`; no anchor → `unknown`. No per-axis `invalid` exists for either.
- A manager is recognised by name or by a goal/topic anchor, never by anchor presence alone: the fleet manager has no subject page, and keying kind on the anchor exported it as a worker.
- The manager-name rule lives in `ManagerNameResolves` (prompt 1) and nowhere else; this prompt only supplies the subject set.
- An empty anchor set is a legitimate answer; an unreadable registry is not — it is an error, never an empty slice.
- The eleven series and label keys are frozen; this prompt adds no series.
- `github.com/bborbe/errors` only; no `fmt.Errorf`. `ctx` threaded through every call that can fail.
- Ginkgo v2 + Gomega, in-package, qualified imports, one suite; fakes are hand-written structs, no mocks library.
- The clock is injected (`libtime.CurrentDateTimeGetter`); `time.Now()` is a defect.
- Do NOT commit — dark-factory handles git.
- Existing tests must still pass.
</constraints>

<verification>
- `make precommit` is NOT runnable in this container (its suite is host-dependent and exceeds the timeout). Run `go build ./... && go test ./pkg/... -count=1` and `golangci-lint run ./pkg/sessioncensus/` instead — both must exit 0. The authoritative `make precommit` runs on the host after all five prompts.
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='manager-headless'` — exits 0 (AC3).
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='entrypoint'` — exits 0.
- `go test ./pkg/sessioncensus/... -count=1 -v -args -ginkgo.focus='anchor'` — exits 0.
- `go test ./pkg/... -count=1 -run TestPkg` — exits 0 (the registry change did not break the root package's suite).
- `grep -c '^## Unreleased' CHANGELOG.md` — prints `1`.
</verification>
