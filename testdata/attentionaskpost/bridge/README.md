# attention-ask `post` parity fixtures — slice 6 of 6 (sibling bridge)

Captured from `scripts/attention-ask.py` at revision `a4561d23e` — the last pin
carrying all nine sibling scripts (`scripts/attention-ask.py` was deleted from
master in `8b54316a5`). Slice 6 is the sibling bridge: `_load`, `_run_script`,
`_scripts_dir`, `_self_goals`, `session_role`.

## Cases (13)

| case | observed value |
|---|---|
| `self-goals-two` | `["Goal A", "Goal B"]` |
| `self-goals-filtered` | `["Goal A", "Goal B"]` (empty, number and null entries dropped) |
| `self-goals-invalid-json` | `[]` |
| `self-goals-nonzero-exit` | `[]` (stdout ignored on a non-zero exit) |
| `self-goals-missing-sibling` | `[]` |
| `self-goals-non-list` | `[]` |
| `self-goals-non-object` | `[]` |
| `self-goals-whitespace-kept` | `["  ", "Goal A"]` |
| `producer-kind-declared-worker` | `"worker"` |
| `producer-kind-declared-goal` | `"goal"` |
| `producer-kind-empty-session` | `"session"` |
| `session-role-loaded` | `true` |
| `session-role-memoized` | `true` |

The disagreeing pair: `self-goals-two` → `["Goal A", "Goal B"]` versus
`self-goals-invalid-json` → `[]`.

The `_self_goals` cases run against a stub `session-scope.py` copied beside the
frozen `attention-ask.py` in a temp scripts dir, so the value is the Python's
own filtering of the stub's stdout, not live vault data.

**Held-out cases** (not in `fixtures.json`, captured from the same pin and
replayed in `pkg/attentionaskpost/bridge_test.go`):

| payload | Python `_self_goals` value |
|---|---|
| `{"self_goals": ["Held Out", 5, ""]}` | `["Held Out"]` |
| `{"self_goals": [" "], "other": 1}` | `[" "]` |
| `{"self_goals": ["a", "b"], "self_topics": ["t"]}` | `["a", "b"]` |

## Python-only mechanics replaced by static Go imports

- `_load` — Python's dynamic sibling loader; Go imports the sibling ports
  (`pkg/sessionrole`, `pkg/sessionscope`, `pkg/ownership`, `pkg/permissiontier`,
  `pkg/delivermessage`, `pkg/answeredattribution`) statically.
- `_scripts_dir` — the directory holding the Python script; no Go counterpart.
- `_run_script` — the 20 s sibling subprocess; Go calls the in-process package
  (`pkg/sessionscope` for `_self_goals`, `pkg.KeeperDetail` for `_keeper`,
  `pkg/delivermessage` for `_deliver_to_manager`). `BridgeTimeout` keeps the 20 s
  bound.
- `answered-attribution.py` — ported as `pkg/answeredattribution`; only
  `cmd_poll` calls `classify`, which is out of scope for `post` and already runs
  in Go via `pkg/attentionaskpoll`.

Regenerate from a frozen checkout of `a4561d23e`:

```
python3 testdata/attentionaskpost/bridge/capture.py \
  --scripts <checkout>/scripts --out testdata/attentionaskpost/bridge/fixtures.json
```
