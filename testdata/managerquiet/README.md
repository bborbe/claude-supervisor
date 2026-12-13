# manager-quiet parity fixture

Captured from `scripts/manager-quiet.py` before it is ported.

## Cases

| case | verdict line | exit |
|---|---|---|
| `armed` | `armed 1 0 0` — one runnable row | 0 |
| `sleep-until` | `sleep-until 0 1 2` + `Sleep until …` | 0 |
| `self-close-terminal` | `self-close 0 0 2` + the close line | 0 |
| `blocked-stands-down` | `stood-down 0 1 2` + `Stood down: …` | 0 |
| `refusal-bad-today` | stderr `manager-quiet: REFUSED — bad --today: …` | 2 |

All four verdicts plus a refusal, from one small vault definition.

## ⚠️ The verdict is state-dependent — a single run can only ever say `armed`

`verdict_for()` (`scripts/manager-quiet.py:494`) returns `armed` while
`count < QUIET_TICKS_TO_STAND_DOWN`, and that constant is **2** (`:130`). The count
is persisted per subject, so a one-shot `--read-only` invocation against a quiet
vault reports `armed` — correctly — and a port that only ever replays that one
observation would look correct while never reaching the verdicts the callers act on.

The capture therefore runs **two warm ticks** that are allowed to write the counter
into a throwaway state dir, then captures a `--read-only` tick. The `warm` field in
`fixtures.json` records how many, so the Go parity test can reproduce the same
sequence rather than guessing.

## ⚠️ `self-close` is not `stood-down`, and the difference is the worker count

A vault whose only row is terminal answers **`self-close`**, not `stood-down`:
`verdict_for()` returns `stood-down` when the live-worker count cannot be read
(`live is None`), and `self-close` when it reads zero (`:516-525`). In this fixture
there is no session id, so the count reads zero and the close arm fires. Both lines
are captured, so a port that collapses the two fails.

## What the vault contains

Built in `capture.py`, not committed as markdown — each vault is a goal page plus one
or two task files, and the definition is easier to review than a dozen tiny `.md`
files. Rows: `Fixture Runnable` (armed), `Fixture Deferred` (`defer_date: 2026-12-20`,
future), `Fixture Terminal` (`status: completed`), `Fixture Blocked` (`blocked_by`
naming an absent task).

Layout follows the reader's own constants: `<vault>/24 Goals/<Goal>.md` and
`<vault>/25 Tasks/<Task>.md`.

Nothing is written outside a temp directory — every case passes `--read-only` and a
throwaway `--state-dir`, so the capture cannot touch a real vault's quiet counters.

## Re-capture

```bash
python3 -I testdata/managerquiet/capture.py
```

Expect the five verdict lines above, exits 0/0/0/0/2.
