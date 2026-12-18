# plugin-version-census parity fixture

Captured from `scripts/plugin-version-census.py` before it is ported.

## ⚠️ This script's consumers call functions, not a subcommand

It has **two live `_load` sites** — `scripts/pane-wake.py:86` and
`scripts/pane-wake-guard.py:71-72` — so `pane-wake` needs its functions by name:
`live_sessions`, `pane_is_ready`, `wezterm_panes`, `_pid_ttys`. The fixture therefore
records **function returns**, and the Go parity test compares against those, not
against stdout. A Go subcommand alone would not satisfy either consumer.

## Cases (31)

| group | cases | what it pins |
|---|---|---|
| `sgr` | 6 | `_sgr_attrs` over real escape sequences: `reset → [0]`, `dim → [0,2]`, `bold → [1]`, `dim-bold → [1,2]`, `fg-colour → [5,38,240]`, non-escape → `[]` |
| `ansi` | 7 | `_plain` and `_visible_is_dim`: dim is `true` only for `\x1b[0;2m`; `dim-then-bold` is **not** dim, because the trailing SGR wins |
| `panes` | 6 | `composer_line` + `pane_is_ready`: ready on an empty or dim composer, not on typed text, not without a prompt, and **the last prompt line wins** (`❯ \noutput\n❯ typed` → not ready) |
| `installed` | 7 | `installed_version` reads the **installPath basename**, not the sibling `version` key; trailing slash handled; `no-entry` / `empty-plugins` / `empty-install-path` / `missing-file` / `malformed-json` all `None` |
| `markers` | 2 | `newest_marker` picks by **mtime alone**: `0.114.1@2000` beats `0.9.0@1000`. A `(mtime, version)` tuple sort would answer `0.9.0`, which is the bug its docstring names. No marker for the pid → `None` |
| `cli` | 3 | `main()`'s CLI arm: the human report and `--json` for a fleet of three sessions (one current, one stale, one unknown), and the `--reload --no-panes` refusal (exit 2) |

### `cli` group — the CLI arm

`plugin-version-census.py` is not package-only: `main(argv=None)` is an argparse CLI with
a success path and exit-2 refusals. Each `cli` case records its inputs beside the output —
`installed` (the `installed_plugins.json` body), `sessions` (the `--sessions-json` list)
and `markers` (`{version, pid, mtime}` written under
`<cache-dir>/claude-supervisor/supervisor/<version>/.in_use/<pid>`), so the Go parity test
can replay them without the live fleet.

| case | exit | stdout / stderr |
|---|---|---|
| `cli-report` | 0 | `installed: 0.500.0 · live: 3 · stale: 1 · unknown: 1` + one stale line (`bbbbbbbb  loaded 0.490.0  worker-b  —`) |
| `cli-json` | 0 | the same rows as JSON: stale first, then unknown, then current (the `census` sort key) |
| `cli-refusal-reload-no-panes` | 2 | stderr `--reload needs pane resolution; --no-panes disables it` |

`--no-panes` is passed on the success cases so the run never touches `wezterm`/`ps`; the
jump target therefore prints as `—` (the em-dash fallback).

## ⚠️ A first attempt captured the live fleet and was thrown away

`panes_for_pids()` was in the first version of this capture, and it returned a **real**
answer — `wezterm` exists on this host, so `wezterm_panes()` listed the actual panes and
the join ran against the actual fleet. That case was removed rather than committed: a
fixture whose value depends on which panes happen to be open is not a fixture.

Its contract is asserted in Go instead, and it is worth stating here because it is easy
to lose in a port: **`None` when either read failed, `{}` when both answered and nothing
joined, a map otherwise** — and never the first collapsed into the second. The caller
prints "no panes" per stale row, so a collapse would report a failure as a measurement.

Likewise `wezterm_panes()`, `_pid_ttys()` and `live_sessions()` shell out to `wezterm`,
`ps` and `liveness-oracle.py`. Stubbing them would record this script's behaviour under
a fake environment rather than its own.

## Re-capture

```bash
python3 -I testdata/pluginversioncensus/capture.py
```

Expect `ansi 7 · sgr 6 · panes 6 · installed 7 · markers 2 · cli 3`.
