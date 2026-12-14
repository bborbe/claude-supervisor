# attention-ask `post` parity fixtures — slice 1 of 6 (`inputs + validation`)

Captured from `scripts/attention-ask.py` before its `post` half is ported to Go.
Slice 1 ports 8 of the 11 functions in its table row: `manager_first_inputs`,
`producer_kind_for` and the refusal in `_producer_or_refuse` call into slices 2/3/6
and land there. Flow order is not build order.

| # | slice | functions |
|---|---|---|
| 1 | inputs + validation + payload | **11** |
| 2 | guard chain | 23 |
| 3 | transport | 13 |
| 4 | ledger | 3 |
| 5 | orchestration | 3 |
| 6 | sibling bridge | 5 |

## Cases (9)

Every case is refused **before** transport, so `items` is always `{}` and the capture
cannot mint a real card. `ATTENTION_STORE_URL` points at a dead address as a second guard.

| case | exit | stream | first line |
|---|---|---|---|
| `no-args` | 2 | stderr | argparse: `required: --dedup-key, --payload` |
| `missing-payload` | 2 | stderr | argparse: `required: --payload` |
| `expires-at-unparseable` | 2 | stdout | `REFUSED: --expires-at 'not-a-date' is not an RFC3339 timestamp.` |
| `expires-at-in-past` | 2 | stdout | `REFUSED: --expires-at '2020-01-01T00:00:00Z' is already in the past …` |
| `subject-page-malformed` | **1** | **stderr** | `REFUSED: --subject-page "badformat" is not kind:vault:name` |
| `mechanism-permission` | 2 | stderr | argparse: `invalid choice: 'permission'` |
| `ttl-env-unparseable` | 2 | stdout | `REFUSED: ATTENTION_ASK_TTL_HOURS='abc' is not a number in (0, 8760]. …` |
| `recommend-not-an-option` | 2 | stdout | `REFUSED: --recommend 'z' is not one of the --option labels` |
| `no-producer-no-session` | 2 | stdout | `REFUSED: no --producer-id and CLAUDE_CODE_SESSION_ID is unset …` |

`no-producer-no-session` is emitted by `_producer_or_refuse` (slice 2) and is **not
replayed by slice 1's test**. The three argparse cases are **exit-code-only**: Go's
`flag` package cannot reproduce Python argparse's usage text.

## The two facts this slice exists to pin

1. **The exit code is not uniform.** `subject-page-malformed` exits **1**; every other case exits **2**.
2. **The refusal stream is not uniform.** `subject-page-malformed` writes `REFUSED` to **stderr**; the rest write it to **stdout**.

## Ordering note

`manager_guard()` loads `manager-menu-guard.py` **before** `--subject-page` is
validated, so a missing guard module prepends its fail-open warning to that case's
stderr. Captured from a full `scripts/` tree, so it is absent here.

Regenerate: `python3 testdata/attentionaskpost/inputs/capture.py > testdata/attentionaskpost/inputs/fixtures.json`
