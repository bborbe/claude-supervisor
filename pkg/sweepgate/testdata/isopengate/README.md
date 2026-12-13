# isopengate goldens

`golden.jsonl` holds the cases `scripts/who-needs-me.py`'s `is_open_gate`
answered. `pkg/sweepgate.IsOpenGate` is proven against it.

**A case that disagrees here is the port's bug, never the golden's.**

## Regenerate

After ANY change to the reference's gate rule (`is_open_gate`, `is_reapable`,
`names_peer_gate`, `is_rendered_panel`, or the `include_panels` knob):

```
python3 -B pkg/sweepgate/testdata/isopengate/capture.py
```

`-B` matters: without it the import writes `scripts/__pycache__/*.pyc`, which are
tracked files in this repo and would show up as a spurious diff.

## What the capture does

`capture.py` imports the reference as a module (its `main()` runs only under
`__main__`, so nothing executes on import) and calls `is_open_gate` once per case
with the record, the open-pane set, the anchored task's status and the
`include_panels` flag. The verdict it returns is written as `want`.

## Coverage

Each branch has at least one case whose `want` flips if that branch is removed,
so the parity spec doubles as a break-test:

| branch | cases |
|---|---|
| answered / kind | `answered is not a gate`, `idle kind is not a gate` |
| parked verb | `parked verb is not a gate` |
| rendered panel + knob | `rendered Stop panel is not a gate`, `rendered Stop panel counts when include_panels` |
| reapable | `close gate on a completed task is not a gate`, `close gate on an in_progress task is a gate`, `close gate with no task store is a gate`, the `pick`-form pair, `parked verb mentioning session-close` |
| peer gate | `closer restating an open pane`, `closer naming a pane that is not open`, `closer naming its own pane`, `closer with no pane set` |

## Retention

Both reference copies stay in the tree on purpose: this directory's goldens come
from `scripts/who-needs-me.py`, while `testdata/sweepgate/reference/sweep-gate.py`
is the pinned parity reference for the four-branch rule. They answer different
questions and neither replaces the other.
