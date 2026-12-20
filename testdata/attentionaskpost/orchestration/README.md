# attention-ask `post` parity fixtures — slice 5 of 6 (orchestration)

Captured from `scripts/attention-ask.py` at revision `a4561d23e` — the last pin
carrying all nine sibling scripts (`scripts/attention-ask.py` was deleted from
master in `8b54316a5`). Slice 5 is orchestration: `cmd_post`, `post_question`,
`_post_and_report`.

## Cases (4) — CLI-level, dead store (`http://127.0.0.1:9`)

| case | exit | stdout |
|---|---|---|
| `ack-with-option` | 2 | `REFUSED: --mechanism ack asks nothing, so --option and --recommend are not allowed …` |
| `empty-option-label` | 2 | `REFUSED: --option must not be empty` |
| `recommend-not-in-options` | 2 | `REFUSED: --recommend 'b' is not one of the --option labels` |
| `store-unreachable-ack` | 1 | `FAILED: attention store unreachable at http://127.0.0.1:9 (…)` |

Regenerate from a frozen checkout of `a4561d23e`:

```
python3 testdata/attentionaskpost/orchestration/capture.py \
  --scripts <checkout>/scripts --out testdata/attentionaskpost/orchestration/fixtures.json
```
