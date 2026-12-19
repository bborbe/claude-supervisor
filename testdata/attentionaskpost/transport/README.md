# attention-ask `post` parity fixtures — slice 3 of 6 (transport)

Captured from `scripts/attention-ask.py` at revision `a4561d23e` — the last pin
carrying all nine sibling scripts (`scripts/attention-ask.py` was deleted from
master in `8b54316a5`). Slice 3 is transport: `_headers`, `_ssl_context`,
`_ca_bundle_candidates`, `_default_context_loads_roots`, `keeper_tag`,
`_report_transport_failure`, `_deliver_to_manager`, `_refuse_and_route`,
`_write_carrier`, `read_carrier`, `_carrier_path`, `_truncated_ref`,
`is_store_item_id`.

## Cases (10)

| case | value |
|---|---|
| `store-item-id-valid` | `true` |
| `store-item-id-short` | `false` |
| `keeper-tag-manager` | `keeper=goal/abc123/OK tier=manager` |
| `keeper-tag-operator` | `keeper=unknown/-/- tier=operator` |
| `headers-no-token` | `{}` |
| `headers-with-token` | `Authorization: Bearer tok` + extra header |
| `truncated-ref-hex-short` | `owner:abc123` |
| `truncated-ref-dashless-uuid` | `null` |
| `carrier-roundtrip` | `written: true`, `read: {"questions": {}}` |
| `carrier-missing` | `null` |

Not captured (unit-tested in Go instead): `_ssl_context` / `_default_context_loads_roots`
/ `_ca_bundle_candidates` (platform-dependent), `_report_transport_failure` (wording
pinned by Go tests), `_deliver_to_manager` / `_refuse_and_route` (injected delivery).

Regenerate from a frozen checkout of `a4561d23e`:

```
python3 testdata/attentionaskpost/transport/capture.py \
  --scripts <checkout>/scripts --out testdata/attentionaskpost/transport/fixtures.json
```
