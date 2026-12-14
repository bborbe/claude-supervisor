# attention-ask `post` parity fixtures — slice 1 of 6 (`inputs + validation`)

Captured from `scripts/attention-ask.py` before its `post` half is ported to Go.

## Slice 1 only

`cmd_post` reaches **58 of the script's 68 functions**. Sliced by posting flow rather
than by the guard chain, the six sets are an exact partition of that closure:

| # | slice | functions |
|---|---|---|
| 1 | inputs + validation + payload | **11** |
| 2 | guard chain | 23 |
| 3 | transport | 13 |
| 4 | ledger | 3 |
| 5 | orchestration | 3 |
| 6 | sibling bridge | 5 |

The other five slices get their own directories beside this one. A slice is not
shipped as part of the 58-function unit; one PR per slice.

**Slice 1's prompt ports 8 of these 11.** `manager_first_inputs`, `producer_kind_for`
and the producer refusal inside `_producer_or_refuse` call into functions owned by
slices 2, 3 and 6, so porting them here would pull most of the remaining port into
this slice. Flow order is not build order: the slice table partitions the closure, it
does not order the work.

## Cases (9)

Every case is refused **before** transport, so `items` is always `{}` and the capture
cannot mint a real card. `ATTENTION_STORE_URL` is still pointed at a dead address as a
second guard.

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

`no-producer-no-session` is emitted by `_producer_or_refuse`, which belongs to the
guard chain (slice 2). It is captured here for completeness but **not replayed by
slice 1's test** — slice 2 owns it.

The three argument-parser cases (`no-args`, `missing-payload`, `mechanism-permission`)
are **exit-code-only** for parity: Go's `flag` package cannot reproduce Python
argparse's usage text, so a port matches their exit code and not their stderr.

## The two facts this slice exists to pin

1. **The exit code is not uniform.** `subject-page-malformed` exits **1**; every other
   case exits **2**. A Go port returning 2 for every refusal diverges on one case.
2. **The refusal stream is not uniform.** `subject-page-malformed` writes `REFUSED` to
   **stderr**; `expires-at-*`, `ttl-env-unparseable`, `recommend-not-an-option` and
   `no-producer-no-session` write it to **stdout**. Callers parse these lines.

Both are easy to miss: the obvious implementation is `exit 2` and `fmt.Println` for
every refusal, which fails on `subject-page-malformed` twice over.

## Ordering note

`manager_guard()` loads `manager-menu-guard.py` **before** `--subject-page` is
validated. With the guard module absent, its fail-open warning
(`attention-ask: manager guard unavailable …`) is prepended to that case's stderr. The
fixtures were captured from a full `scripts/` tree, so the warning is absent here; the
port must preserve the ordering even though this slice's fixtures do not show it.

## Regenerate

```bash
python3 testdata/attentionaskpost/inputs/capture.py > testdata/attentionaskpost/inputs/fixtures.json
```

The store-unreachable case (`FAILED: attention store unreachable …`) belongs to slice 3
(transport) and is deliberately not in this set.
