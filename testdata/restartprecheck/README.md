# restart-precheck parity fixture

Captured from `scripts/restart-precheck.py` before it is ported.

## ⚠️ Its consumers call functions, not a subcommand

It has **three live `load_sibling` sites** — `scripts/close-idle-tab.py:75`,
`scripts/close-worker.py:1320`, `scripts/reap-idle-headless.py:100` — so the fixture
records function returns and printed output, and the Go parity test compares against
those. A Go subcommand alone would satisfy none of the three.

## What makes this capturable: every store call takes an injectable `get`

`store_get` talks to a live attention store, but `card_is_live_channel`,
`gate_is_answerable` and `has_open_own_card` all accept a `get` and call it by path. The
capture supplies a fixture `get`, so it pins the **decision**, not the transport.

## Cases (22)

| group | cases | what it pins |
|---|---|---|
| `card_is_live_channel` | 7 | open+poll → True; open+`message` → **False** (`SendMessage` refuses a headless worker); answered+delivered → True; answered+failed → False; answered with no delivery report → **`StoreUnreadable`**, never "never delivered"; closed-without-answer → False; absent → False |
| `gate_is_answerable` | 5 | a pane session is always answerable; a headless one is released by its own open card or a live card id; a **`message`-mechanism** card id → **False**; an unreadable store → **True** (fails closed to `gate-held`) |
| `reaches_headless` | 3 | `message` → False, any other or absent mechanism → True |
| `refuse` | 2 | the printed pair — the bare reason token on line 1, then `❌ <reason>: <detail>`; exit 1 |
| `occupants` | 4 | one live other in the same cwd; no cwd → 0; `pid 0` and a negative pid are not alive |
| `worktree` | 1 | `not-a-repo` — a plain temp dir, which cannot vary |

## ⚠️ A first version of this capture was non-discriminating

All four `gate_is_answerable` cases returned **True**. The cause: `has_open_own_card`
reads `/api/1.0/attention?limit=1000` — with the `?limit=` — and the capture supplied the
bare `/api/1.0/attention`. That answered `None`, raised `StoreUnreadable`, and
`gate_is_answerable`'s deliberately broad `except` swallowed it and returned True. So the
fixture looked like four passing cases while testing nothing, and the one case that
should have been **False** was silently True.

Fixed by using the real path, which made the `message`-mechanism case return False and
added an explicit unreadable-store case. The lesson generalises: a fixture whose every
case returns the same value is not evidence, it is decoration — check that the cases
disagree before trusting them.

## Re-capture

```bash
python3 -I testdata/restartprecheck/capture.py
```

Expect `card 7 · gate 5 · reach 3 · refuse 2 · occupants 4 · worktree 1`.
