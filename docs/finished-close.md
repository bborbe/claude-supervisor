# Closing a finished session

A session whose page is `completed` or `aborted` normally ends itself through
`/vault-cli:session-close`. The `finished-close` job (`pkg/managerfleet/finished_close.go`)
ends the one that did not. One rule covers task, goal and topic sessions, headless and
in a tab.

## Which sessions

Every live session with at least one `completed` or `aborted` page, joined on the page's
`claude_session_id` (`VaultAPIFlaggedRowsSource.FinishedRows`). `hold`, a future
`defer_date` and `in_progress` are not finished. A vault family whose flagged tick is
disabled is not served.

## The steps

The job ticks every 5 minutes. A session must have been idle for 15 minutes, measured
by its transcript's age. A resumed session has one transcript per directory it ran in;
every check reads the newest.

1. **Ask.** A tab gets `/vault-cli:session-close` typed into its pane, once, so notes and
   progress are saved. Skipped when the transcript shows the close already ran, when no
   terminal shows the session, and for a headless session, which has no pane.
2. **Close.** On a later tick, when the session is still there and has been silent for 2
   minutes, the job closes it through `Stopper.CloseGuarded`, the close every other path uses.

A session idle from minute 0 is asked by minute 20 and closed by minute 30, unless its
own close turn is still running. A prompt typed after the ask starts the 15 minutes over.
So does an answered question, a declined tool call, and a prompt queued during the close turn.

## What stays open

| Token | Why |
|---|---|
| `unfinished-page` | the session also holds a page that is not finished |
| `held-session` | operator hold, by id or by the Hold window, or a hold that cannot be ruled out |
| `busy-target` | not idle, including a running background shell |
| `dirty-worktree` | the only session in a worktree with tracked changes |
| `awaiting-answer`, `gate-held`, `gate-unanswerable` | an operator question is open: any closer verb but `nothing` and `later`, an open card, or cards that cannot be read. This includes a closer that only asks for the close |
| `draft-in-composer` | text is typed but not sent, or the pane could not be read; checked once before the close, which then takes a few seconds |
| `live-workers`, `liveness-unknown` | a manager's workers are live or cannot be counted |
| `ask-failed` | the ask could not be typed, for example over a draft; retried next tick |
| `idle-age-unknown`, `not-in-registry`, `registry-unreadable` | not enough evidence to close |

The `terminal-task` reaper applies the page, hold, busy, worktree, question and live-worker
guards too, and leaves a tab to this job (`tab-asked-first`), because it cannot ask. The idle reaper leaves
a finished session to this job, except one that also holds an unfinished page or that this
job cannot judge.

## The log

```
job=finished-close action=close vault=<v> kind=<k> name="<page>" session=<sid> step=<asked|closed|-> result=<sent|closed|refused:<token>> detail="…"
```

`step=asked result=closed` means the session closed itself after the ask; `step=closed`
means the daemon did. A close without the ask names why in `detail` (`not asked: …`), as
do the flagged tick's close of a detached session and the `terminal-task` reaper
(`not_asked=headless`) and the stop of a headless worker at the end of its turn
(`not_asked=headless-turn-end`). A refusal is logged once per reason, not on every tick.
