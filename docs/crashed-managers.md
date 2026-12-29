# Crashed managers — the lapse card contract

The card raiser is `claude-wrapper -crashed-managers-mode post` (Go: `pkg/crashed_managers.go`),
run by the fleet round (`commands/steps/voice-notify.md`). It raises at most **one open attention card per uncovered
subject** whose manager is alive but whose loop has lapsed, so a manager that stopped arming is
named to a person instead of going silent.

## The two lapsed readings

`claude-wrapper manager-liveness --state` classifies a subject's loop. Two of its answers are a lapse:

| state | means |
|---|---|
| `STALE` | no round, no work, no gate — the loop is dead. |
| `LAPSED` | the arm file is past the hard cap (`DECLARED_K × declared` for the model tiers, `GOAL_BOUND_K × observed` for the goal tier) while the manager's transcript still moves — the manager is alive but will not be woken again. |

Both raise the same card. A `LAPSED` manager is the harder case to notice: its session reads
`LIVE`, so nothing looks dead, but its loop will not re-arm and no keep-alive restarts it.

## What cards

A subject cards only when **all** of these hold:

1. It has a page under `24 Goals/` (goal branch) or `23 Topics/` (topic branch). A record with no
   page is an **abandoned record**, never a card.
2. On the goal branch the page reads `status: in_progress`. A todo / backlog / completed goal has
   no running manager to keep, so it is reported, never carded. On the topic branch the page is
   neither `completed`, `aborted` nor on `hold`, for the same reason; any other status still cards.
3. `claude-wrapper manager-liveness --state` reads `STALE` or `LAPSED`.
4. The page records a `claude_session_id` and `claude-wrapper liveness-oracle --check` answers `LIVE`. An
   `ABSENT` session is an abandoned record; an undecidable probe is never a card.

## What never cards

`STOPPED` (a deliberate stand-down, or a finished page), `SLEEPING` (a date-gated wait), `OK`, `WORKING`, `IDLE`,
`EXITED`, `UNARMED`, `WRONG-BRANCH`, and any probe failure (`INVALID` / `UNREADABLE`). A
**fleet** record is counted and reported but never carded: it has no page to carry a session id,
so live-but-lapsed cannot be established.

## The card

- **Dedup key** `fleet-crashed-manager:<branch>--<base>`. The store's open-scoped suppression
  makes this **one open card per subject** however many times the reporter runs while the state
  persists — not one card per check.
- **Payload** names the subject, its tier (`[goal]` / `[topic]`), the live session id's first 8
  characters, and the age/limit detail.
- **Options** `restart it` (recommended) / `not now`.
- **Output.** `-crashed-managers-mode json` prints every row with `card: true|false` and the
  reason (the diagnosis form, posts nothing). `-crashed-managers-mode post` prints only the
  carded rows plus a summary count line.
  Exit `2` is REFUSED (an unreadable state dir, vault folder, page or board) and must never be
  read as "no crashed managers".

## The notify tick's lapse card

`manager-liveness --check` reports a `LAPSED` subject as owed (same as `STALE` / `INVALID`), so
the wrapper daemon's `manager-liveness-notify` tick counts it in its `lapses=` line and raises
**one attention card per lapsed subject** (`producer_id` `claude-wrapper-manager-liveness`, dedup
key `manager-lapse|<slug>`). The payload names the subject, the session id and the age. A failed
card post is retried on later ticks until the card exists or the manager arms, and a stale card
left open from an earlier lapse is replaced rather than suppressing the new one. The card is
withdrawn on the tick after the manager next arms (its cadence record is newer than the card) —
never on the silent tick after the checker's ack, which emits no line while the manager is still
lapsed.
A `STALE` reading keeps its existing escalation and raises no card; `WORKING`, `IDLE`, `OK`,
`SLEEPING`, a stood-down manager (`.reset` record or legacy `.stopped` marker) and a terminal
subject raise nothing.

## Scope

Card only where no keep-alive covers the manager (operator decision 2026-10-29). A goal
manager's own round, the wrapper's flagged tick and the topicless keeper all leave a **LIVE-but-
lapsed** loop untouched, so such a goal manager is uncovered and carded; a topic manager is
likewise uncovered. Nothing sits above a fleet manager, but with no page there is no session id
to probe, so a fleet record is never carded.

## History

Until 2026-12-08 the reporter acted on `STALE` only. A goal manager that read `LAPSED` — alive,
its transcript moving, but past the hard cap — raised nothing: measured on 2026-12-08, one read
`LAPSED` at age 49840 s against a 2527 s cap (~13.8 h) and no card was raised until a person read
a refused spawn. `LAPSED` is now carded the same as `STALE`.
