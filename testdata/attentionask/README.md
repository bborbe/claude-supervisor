# attention-ask parity fixture — `poll` only

Captured from `scripts/attention-ask.py` before it is ported.

## ⚠️ `poll` only. `post` is a separate capture, and much larger.

`attention-ask.py` is 2,641 lines and 68 functions. Measured closure per subcommand:

| subcommand | transitive closure | needed by |
|---|---|---|
| `poll` | **12 of 68 functions** | `scripts/pane-wake.py:103` |
| `post` | **58 of 68 functions** | `scripts/drive-escalate.py:311` |
| `post-batch` | 47 | nothing in this task |
| `decline` | 5 | nothing in this task |

**`post` alone is 85% of the script.** It is a cluster to slice, not a leaf to capture —
the same finding the parent row made about its own 32-def clusters. This file pins
`poll`, which is bounded and is the one `pane-wake` needs; `post` needs its own capture
and its own slices.

## The store is a fixture HTTP server, not a stub

`STORE` is read from `ATTENTION_STORE_URL` at import, so the capture points the real
script at an in-process server and exercises the real `fetch_item` / `_headers` path.
Stubbing `fetch_item` would have recorded the decision under a fake transport; this way
the store client is under test too.

## Cases (8)

| case | first line | exit |
|---|---|---|
| `open-item` | `OPEN` | 0 |
| `answered-unattributed` | `NOT_OPERATOR_ANSWERED: … no answered_client …` | 0 |
| `answered-operator` | `ANSWERED: option: 1` + `ANSWERED_BY:` + `ANSWERED_CLIENT:` | 0 |
| `answered-automated` | `NOT_OPERATOR_ANSWERED: … automation: true …` | 0 |
| `answered-at-flag` | as operator, **plus `ANSWERED_AT:`** | 0 |
| `not-found` | `FAILED: no such item <id>` | 1 |
| `refused-short-id` | `REFUSED: 'abc123' is not a store item id …` | 2 |
| `refused-empty-id` | `REFUSED: '' is not a store item id …` | 2 |

Four distinct terminals from the same visible answer, plus the `--answered-at` line and
the three refusal arms.

## ⚠️ Two traps the fixture exists to catch

1. **`answered_client` must be a dict.** A string is treated as *absent*
   (`answered-attribution.py:104`), so the same answer silently degrades from
   `ANSWERED` to `NOT_OPERATOR_ANSWERED`. A port that reads the field as a plain string
   flips the terminal on real records.
2. **`automation: true` is not an operator answer.** It reaches
   `NOT_OPERATOR_ANSWERED` with its own reason, so a port that collapses "answered" into
   one boolean loses the distinction the gate depends on.

The exit codes are not a boolean either: **0** answered/open, **1** a real absence,
**2** a bad argument. The `REFUSED` comment in the script states why 2 is not 1 — a
caller that conflates them reads a live card as gone.

## Re-capture

```bash
python3 -I testdata/attentionask/capture.py
```

Expect the eight lines above, exits 0/0/0/0/0/1/2/2.
