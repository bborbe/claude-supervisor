# pane-wake-guard parity fixture

Captured from `scripts/pane-wake-guard.py` before it is ported.

## ⚠️ This is the script that needs BOTH shapes

It is exec'd (`scripts/manager-wake.py:424`, `subprocess.run([sys.executable, GUARD, …])`)
**and** `_load`ed (`scripts/pane-wake.py:87`, `_load("pane_wake_guard", …)`). A
package-only port leaves the exec running; a subcommand-only port leaves the load
broken. So every case here records **two** observations:

- `module_verdict` — `verdict()` called directly, the shape the `_load` consumer uses
- `stdout` / `exit` — the CLI's own line, the shape the exec consumer parses

They agree in every case today. A port that implements only one shape fails the other
half of the fixture, which is exactly what this file exists to catch.

## Cases — one per branch of `verdict()`

| case | verdict | exit |
|---|---|---|
| `wake-empty-composer` | `wake` | 0 |
| `wake-dim-suggestion` | `wake:suggestion` | 0 |
| `skip-composer-not-empty` | `skip:composer-not-empty` | 1 |
| `skip-no-composer` | `skip:no-composer` | 1 |
| `skip-machine-wait` | `skip:machine-wait` | 1 |
| `wake-machine-wait-allowed` | `wake` (`--allow-machine-wait`) | 0 |
| `skip-operator-ask` | `skip:operator-ask` | 1 |
| `wake-operator-ask-nothing` | `wake` (`👤 You: nothing`) | 0 |
| `skip-modal-select` | `skip:modal-select` | 1 |
| `skip-option-list` | `skip:option-list` | 1 |
| `skip-sleeping-subject` | `skip:sleeping` | 1 |
| `skip-blocked-future-date` | `skip:blocked` | 1 |
| `unreadable-missing-file` | `error:unreadable` | 2 |

The whole verdict vocabulary is covered, including the two arguments that flip a skip
into a wake (`--allow-machine-wait`, and the `👤 You: nothing` closer, which is the one
operator-ask line that does not block).

## ⚠️ Exit codes are not a boolean

`wake*` → **0**, `skip:*` → **1**, anything else → **2**. A port that returns 0/1 only
loses the UNREADABLE distinction, and `manager-wake.py` treats an unreadable guard
differently from a refusal — the first is "cannot tell", the second is "do not wake".

## Not captured: `read_pane()`

It shells out to `wezterm cli get-text --escapes --pane-id`, which a capture cannot
assume is available. `--text-file` drives the same `verdict()` the pane read feeds, so
the decision logic is fully covered; the wezterm read is one subprocess call, not a
branch. A port must keep `read_pane` returning `None` on a non-zero exit or an
`OSError` — that `None` is what produces the `error:unreadable` case above.

## Re-capture

```bash
python3 -I testdata/panewakeguard/capture.py
```

Expect the thirteen verdicts in the table, exits 0/0/1/1/1/0/1/0/1/1/1/1/2.
