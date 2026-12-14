---
status: draft
created: "2026-12-14T14:40:00Z"
---

# attention-ask post: port the pure input helpers to Go

<summary>
- `claude-wrapper attention-ask post` starts existing as a real subcommand
- The argument-reading and validation helpers stop needing `python3`
- The two refusal behaviours callers parse are reproduced exactly
- Refusals keep the same exit code and the same output stream the Python uses
- Refusals that only Python's argument parser can produce are recorded as exit-code-only
- Existing `poll` behaviour is untouched
- No caller is switched yet; the Python remains in place
</summary>

<objective>
Port the dependency-free half of `attention-ask.py post`'s input and validation stage into `claude-wrapper` Go, so the posting path stops requiring a Python interpreter for argument handling. This is slice 1 of six; it delivers the subcommand skeleton plus the pure helpers, and leaves every helper that depends on a later slice for that slice.
</objective>

<context>
Read `CLAUDE.md` for project conventions.

Read `main_subcmd_attention_answer.go` — the closest precedent: a verb-dispatched subcommand that delegates to a `pkg` package. Also read `main_subcmd_pane_wake_guard.go` and `main_subcmd_pane_wake_guard_test.go` for the fixture-replay test shape and the doc-comment style.

Read `main_subcommands.go` for the registry contract. `dispatchSubcommand` looks up `subcommands[argv[1]]` and passes `argv[2:]` to the runner, so registering `"attention-ask"` means a `post` runner receives `["post", …]`.

Read `scripts/attention-ask.py` for the source behaviour. The functions in scope are `_positive_float_env`, `_ask_ttl_hours`, `_expires_at_or_default`, `_validated_expires_at`, `_option_labels`, `build_options`, `subject_of` and `resolved_session_id`.

Read `testdata/attentionaskpost/inputs/README.md` and `testdata/attentionaskpost/inputs/fixtures.json` — the captured cases and the two behaviours they exist to pin.
</context>

<requirements>
1. Create `main_subcmd_attention_ask.go`. In `init()`, call `registerSubcommand("attention-ask", runAttentionAsk)`. `runAttentionAsk(argv []string) int` dispatches on `argv[0]`: `"post"` runs the ported path; anything else prints `attention-ask: unknown verb` to stderr and returns 2. `post-batch` and `decline` are later slices — the unknown-verb branch is a placeholder for them, not final dispatch.

2. Create `pkg/attentionaskpost/inputs.go` porting exactly these eight functions, keeping the Python names' intent and reading each docstring's `⚠️` notes — every one records a real defect the code exists to prevent:

   ```go
   func PositiveFloatEnv(name string, def float64, max float64) (float64, error)
   func AskTTLHours() (float64, error)
   func ExpiresAtOrDefault(raw string, ttlHours float64, now time.Time) (string, error)
   func ValidatedExpiresAt(raw string, now time.Time) (string, error)
   func OptionLabels(options []Option) []string
   func BuildOptions(labels []string, recommended string) ([]Option, error)
   func SubjectOf(value string) (*Subject, error)
   func ResolvedSessionID(environ map[string]string) string
   ```

   Adjust the exact parameter shapes to fit the call sites you build, but keep the behaviour identical to the Python.

3. Three helpers belong to slice 1's list but depend on later slices — **do not port them here**: `manager_first_inputs` and `producer_kind_for` (they call `is_worker_poster`, `_self_goals`, `_keeper`, `resolve_vault`, `manager_first_verdict`, `read_carrier`, `keeper_tag`, `session_role`, `_ssl_context`, `_headers`), and the producer refusal in `_producer_or_refuse`, which belongs with the guard chain. Porting them here would pull most of the remaining port into this slice.

4. Reproduce the refusal contract exactly, and put the mapping in `runAttentionAsk`. There are **two distinct error classes**, not one:
   - `SubjectOf` failure (`--subject-page`) → write `REFUSED: …` to **stderr**, return **1**. The Python raises `SystemExit` here.
   - Every other **`_ConfigRefused`-class** refusal in this slice → write `REFUSED: …` to **stdout**, return **2**. (The three argument-parser cases are a third class and are covered by requirement 6.) The Python raises `_ConfigRefused`, which a later slice's `_post_and_report` catches; because that catcher does not exist yet, `runAttentionAsk` must do the mapping itself.
   Model these as two distinct Go error types so a caller cannot conflate them. Do not unify the streams or the codes — `testdata/attentionaskpost/inputs/fixtures.json` records both, and a port returning 2/stdout for every refusal fails two of its cases.

5. Register the **complete** `post` flag set — every flag on the `post` subparser in `scripts/attention-ask.py` (`~2470-2561`): `--dedup-key`, `--payload`, `--context`, `--vault`, `--mechanism`, `--option`, `--recommend`, `--force`, `--producer-id`, `--producer-kind`, `--liveness-ref`, `--subject-page`, `--interrupt-class`, `--risk`, `--expires-at`, `--closer`, `--subject`, `--manager-declined`. Registering the whole set now means later slices do not re-touch this block; the flags this slice has no reader for (`--force`, `--subject`, `--manager-declined`, `--closer`, `--risk`, `--interrupt-class`, `--liveness-ref`, `--producer-kind`, `--context`, `--vault`) are **accepted and ignored** until their slice — register them, do not act on them. Validate `--mechanism` against `{message, ack}` and reject `permission`, matching the Python's `choices`.

6. Add `main_subcmd_attention_ask_test.go` that:
   - asserts `subcommandNames()` contains `"attention-ask"`;
   - asserts `dispatchSubcommand([]string{"claude-wrapper", "attention-ask", "post"})` returns `(2, true)` — the registry boundary, so a rename cannot silently orphan the subcommand. ⚠️ Pass the FULL argv, where `argv[0]` is the binary name: `dispatchSubcommand` indexes `argv[1]`, so `[]string{"attention-ask", "post"}` looks up `"post"` and returns `(0, false)`;
   - loads `testdata/attentionaskpost/inputs/fixtures.json` and replays every case through `runAttentionAsk`, comparing the exit code and the stream each case records;
   - treats the three argument-parser cases (`no-args`, `missing-payload`, `mechanism-permission`) as **exit-code-only**: Go's `flag` package cannot reproduce Python argparse's usage text, so assert the exit code and skip the stream comparison for those three, with a comment naming why;
   - **skips `no-producer-no-session`** with a comment naming it as a guard-chain (slice 2) case owned by `_producer_or_refuse`.

7. Add unit tests for `pkg/attentionaskpost` reaching **≥80% statement coverage**. Cover the boundary cases the docstrings call out: empty env value vs unset, `nan`/`inf`/`0`/over-max TTL, a `--subject-page` whose name contains colons (must split from the right), and an `--expires-at` with no timezone.

8. Add a `## Unreleased` section to `CHANGELOG.md` — none exists today; the file starts at `## v0.490.0`, so place the new section above it — containing one entry beginning `- feat: ` that describes the new subcommand. `scripts/check-changelog.py` rejects entries that do not start with `- feat:` / `- fix:` / the other accepted prefixes.

9. Before finishing, re-run `<verification>` and confirm it passes. Then walk each requirement above against the change and confirm it is met.
</requirements>

<constraints>
- Do NOT commit — dark-factory handles git.
- Do NOT switch any caller. `scripts/drive-escalate.py` keeps invoking the Python; that switch belongs to the task that owns `drive-escalate`.
- Do NOT delete `scripts/attention-ask.py`.
- Do NOT change `attention-ask`'s `poll` behaviour. Its fixtures live at `testdata/attentionask/` and must keep passing.
- Existing tests must still pass.
- Follow the project's error and logging conventions as demonstrated in the files named under `<context>`.
</constraints>

<verification>
Run `make precommit-go` -- must pass. This is the target that runs `go test -mod=mod -count=1 ./...`; `make precommit` does NOT run the Go tests, so it cannot see a broken port.
Run `go test -cover ./pkg/attentionaskpost/` -- must report statement coverage of at least 80.0%.
Run `make check-changelog` -- must pass.
Do NOT run `make precommit`: it depends on `test`, which needs `server/node_modules`, and it fails on a fresh worktree for reasons unrelated to this change.
</verification>
