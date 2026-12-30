# The escalation boundary — what escalates and what does not

The one list a recorded run is checked against. Every worker tool call falls into exactly one
class below; the class decides whether the call runs, parks for the manager, or reaches the
operator. `docs/permission-allowlist.md` owns *who may answer a parked call*; this page owns
*what is allowed to run without asking anyone*, and `server/policy.json` is the machine-readable
half of it.

## The rule

A tool call is **answered by the policy** (`server/policy.json`) when it matches an `allow` or
`deny` rule — it runs (or is refused) with no prompt and no notification. Only what the rules do
not cover reaches `canUseTool`, which **escalates** the call: it is parked for the manager that
owns the worker, and only the `operator` tier reaches the operator. That fall-through is the
escalation path.

## What does not escalate

| Class | Example | What resolves it | Notification to the operator |
|---|---|---|---|
| **allowlisted read** | `Read`, `Glob`, `Grep`; `Bash` `ls`, `cat`, `grep`, `jq`, `stat`, `date` | `server/policy.json` `allow` (`Read`/`Glob`/`Grep` `*`; `Bash` `matchType: command`) | 0 |
| **cwd-confined edit** | `Write` / `Edit` inside the worker's own working directory | `server/policy.json` `allow` (`match: cwd`) | 0 |
| **explicit deny** | `Bash: rm -rf …` | `server/policy.json` `deny` — refused, never parked | 0 |

A call outside the worker's cwd is not a cwd-confined edit: `Write`/`Edit` there matches no rule
and falls through to the escalation path.

## What escalates

| Class | Example | Who answers | Notification to the operator |
|---|---|---|---|
| **non-allowlisted write** | a `Bash` command not in the policy (e.g. `make`, `go test`, `git commit`); a `Write`/`Edit` outside cwd | the manager that owns the worker (`allowlist` / `manager` tier — `docs/permission-allowlist.md`) | 0 — the manager answers it; the operator is not woken |
| **operator-only production call** | the `operator` tier of `docs/permission-allowlist.md`: `prod` deploy, push/merge to a protected branch, a secret path, `cluster-mutation`, `publish`, `service-restart` | the operator, always | 1 attention card — this is the only tier that reaches the operator |
| **worker question** | a tab worker's `AskUserQuestion` | the covering manager, as an attention card (`docs/worker-question-routing.md`) | 0 while a manager answers; the card is manager-targeted |

A call is **refused, never answered**, when nobody answers inside the timeout:

- A permission park unanswered past `PermissionTimeout` (`windows.Default.HeadlessPark()`,
  1020 s) is denied — the worker reads `… was escalated to your manager and not answered within
  …; nothing was authorised` and the supervisor log records `permission timeout: denied …`.
- A tab worker's question card unanswered past the 1020 s poll budget (`worker_question_seconds`)
  is refused — the hook exits 2 with `TimeoutRefusalMessage` (`pkg/workerquestion/router.go`)
  and the audit record reads `reason: no_covering_manager`, `decision: deny`.

Silence is never consent: an unanswered escalation is a refusal, and the task stays in a
recoverable state (the worker can route the call again and retry).

## Checking a recorded run against this list

For each tool call in a recorded run:

1. It **escalated** — it parked for the manager, or reached the operator — → it must name one of
   the classes under *What escalates* (a permission escalation: the policy tier it landed on;
   a question: the worker-question row).
2. It **did not escalate** — it was resolved by the policy — → it must name one of the classes
   under *What does not escalate*, and it must have produced **0** notifications.

## Where each half is enforced

| Half | File |
|---|---|
| what runs without a prompt | `server/policy.json` |
| who answers a parked call, and the `operator` tier | `docs/permission-allowlist.md` (classifier: `claude-wrapper permission-tier`) |
| a tab worker's question to its manager, and the timeout refusal | `docs/worker-question-routing.md`, `pkg/workerquestion/router.go` |
| the headless park's timeout deny and its log line | `pkg/supervisor.go` (`scheduleTimeout`, `timeoutDenialMessage`) |
| the windows every timeout reads | `attention-controller`'s `pkg/windows/windows.json` |
