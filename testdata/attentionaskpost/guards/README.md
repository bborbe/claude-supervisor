# attention-ask `post` parity fixtures — slice 2 of 6 (guard chain)

Captured from `scripts/attention-ask.py` at revision `8b54316a5^` — that script was
deleted from master in `8b54316a5` when the port completed, so these are frozen captures
and re-running `capture.py` needs a checkout at `8b54316a5^`. Slice 2 is the guard chain:
23 functions, and the five sibling edges that belong to it (`owner.py`,
`permission-tier.py`, `manager-menu-guard.py`, `task-decision-resolver.py`,
`session-liveness.py`).

## Cases (4) — all refused before transport, so `items` is `{}`

| case | exit | stream | first line |
|---|---|---|---|
| `no-producer-no-session` | 2 | stdout | `REFUSED: no --producer-id and CLAUDE_CODE_SESSION_ID is unset …` |
| `reload-route-no-subject` | 2 | stdout | `REFUSED: --subject is required when an option or payload names /reload-plugins …` |
| `pane-ask-refusal` | 2 | stdout | `REFUSED: this card asks the operator to type into pane 42 …` |
| `manager-declined-invalid-id` | 2 | stdout | `REFUSED: --manager-declined 'not-a-valid-id' is not a store item id` |

Every case exits **2** and writes `REFUSED` to **stdout** — unlike slice 1, where
`--subject-page` was the one stderr/exit-1 exception.

`CLAUDE_CODE_SESSION_ID` is deliberately absent from the capture environment: the
producer refusal depends on it being unset.

Regenerate: `python3 testdata/attentionaskpost/guards/capture.py > testdata/attentionaskpost/guards/fixtures.json`
