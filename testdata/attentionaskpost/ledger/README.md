# attention-ask `post` parity fixtures — slice 4 of 6 (ledger)

Captured from `scripts/attention-ask.py` at revision `a4561d23e` — the last pin
carrying all nine sibling scripts (`scripts/attention-ask.py` was deleted from
master in `8b54316a5`). Slice 4 is ledger: `record_asked`, `record_posted_closer`,
`fetch_item`.

## Cases (4)

| case | observed value |
|---|---|
| `record-asked-roundtrip` | `written: true`; `questions["dedup-1"]` has `manager_session_id`, `round_seconds: 900`, `asked_at: 1800000000.0` |
| `record-posted-closer-both-keys` | identical records under producer and session id (`closer`, `dedup_key`, `item_id`, `ts`) |
| `record-posted-closer-empty-closer` | no-op (`noop: true`) |
| `fetch-item-dead-store` | error `URLError` against `http://127.0.0.1:9` |

Regenerate from a frozen checkout of `a4561d23e`:

```
python3 testdata/attentionaskpost/ledger/capture.py \
  --scripts <checkout>/scripts --out testdata/attentionaskpost/ledger/fixtures.json
```
