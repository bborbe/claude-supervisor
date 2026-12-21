# Resource Locks

A topic page declares a shared resource — a GPU, a render farm, a single host — and the goals that
use it take it **exclusively**. A goal manager checks the lock before it **starts or nudges** a
worker that uses the resource, and a goal that is not next renders `WAITING` naming the holder.

`scripts/resource-lock.py` is the one implementation of the format and the verbs. This page is the
prose home; the code and its tests are the source of truth for behaviour.

## Why

Under the strict manager tree (`docs/session-tiers.md`) a topic manager does not drive the workers
of a goal whose goal manager is an owner, so a resource shared across goals has no arbiter. Three
goals of one topic all rendering on `sun`'s single 16 GB GPU would start at once and run out of
memory. The lock is the arbiter the topic tier cannot be.

## The declaration

Add one section to the topic page:

```markdown
# Resource Locks

## gpu

- **Resource:** sun GPU, 16 GB
- **Exclusive:** yes
- **Order:**
  1. [[Elin Carries a VYRMA-Style Music Video]]
  2. [[Create AI-Generated Videos with Consistent Character]]
  3. [[Poppy Presents Her First Educational Video]]
```

- `## <name>` opens a resource block. The name is the `--resource` slug (lowercased, non-alnum →
  `-`).
- `**Resource:**` is the human label `show` prints.
- `**Exclusive:** yes` makes it a mutex. `no` documents an order without taking a lock (the default
  for a declared resource is `yes`).
- `**Order:**` lists the goals that use the resource, in priority order — **membership is the
  declaration**: a goal named here is subject to the lock, and one omitted is not (it proceeds
  unlocked). The order itself is advisory (rendered by `show`); the `Exclusive` lock serializes,
  it does not schedule. A goal is identified by its wikilink basename.

A page with the section but no `## ` block declares nothing.

## The holder store

`~/.local/state/claude-supervisor/resource-locks/<vault-slug>/<topic-slug>/<resource-slug>.json`, overridable with
`RESOURCE_LOCK_DIR`. It records `holder_goal`, `holder_session` and `acquired_at`.

## Verbs

```bash
# what is declared, and who holds it
scripts/resource-lock.py --vault <root> --topic "<topic>" --show

# may this goal start/nudge now?  go | wait <holder> <session> | not-declared | cannot-tell
scripts/resource-lock.py --vault <root> --topic "<topic>" --resource gpu --goal "<goal>" --check

# take it (records the goal manager's session as the holder)
scripts/resource-lock.py --vault <root> --topic "<topic>" --resource gpu --goal "<goal>" \
  --session "$CLAUDE_CODE_SESSION_ID" --acquire

# release it when the worker finishes or exits
scripts/resource-lock.py --vault <root> --topic "<topic>" --resource gpu --goal "<goal>" --release
```

## Verdicts

| verdict | meaning |
|---|---|
| `go` | the caller may start/nudge — the lock is free, stale, or already its own |
| `wait` | another goal holds a live lock; the holder goal and session are named |
| `not-declared` | the topic page does not declare this resource |
| `cannot-tell` | the topic page could not be read — never treated as `go` |

## Release and staleness

A holder releases explicitly when its worker finishes or exits (`--release`). The recorded
session is the **goal manager's**, not the worker's: the goal holds the lock, and the worker's
own session is not known at acquire time (the act leg decides the start and hands it to the
caller that spawns). A live goal manager therefore means a live lock; when the goal manager
dies, its workers are orphaned and the lock is reclaimable.

A holder whose session is no longer `LIVE` is **stale** and reclaimable: `--check`/`--acquire` read liveness
through `scripts/owner.py`'s `session_verdict`, the same instrument the ownership resolver uses, so
the lock and the manager tree cannot disagree about whether a session is alive. A liveness read
that **fails** is `cannot-tell` — the lock is treated as held and never stolen on a read that did
not answer.

## How the goal manager uses it

`agents/goal-drive.md` asks the lock before it opens or nudges a worker whose goal is declared on
a resource. The verdict decides the act:

- `go` → `--acquire` (if starting) and proceed;
- `wait` → do not start or nudge; render the row `WAITING` naming the holder (`resource <name>
  held by <holder goal>`);
- `not-declared` → the goal uses no declared resource; proceed unchanged;
- `cannot-tell` → hold, and report the unreadable page — never start on a failed read.

On reap of the holder's worker, or when the holder's session exits, the goal manager runs
`--release` so the next goal in the order proceeds.

## Scope

- Arbitration is only for resources **declared on a topic page**; undeclared resources are not
  arbitrated.
- The lock is per topic, per resource. There is no cross-topic scheduling.
- Topic managers still do not drive goal workers — the strict tree is unchanged; the lock is what
  lets each goal manager stay within its own authority and still not collide.

## Migration

The `AI Character Studio` topic already carries an operator-decided `# GPU Order` section (one job
at a time, `nvidia-smi` check before each start) that nothing enforces yet. Moving it to the
`# Resource Locks` format above is a separate follow-up; this page defines the format that
follow-up targets.
