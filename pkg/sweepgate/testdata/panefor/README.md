Fixtures for `pane_for`, captured from `scripts/who-needs-me.py`.

| file | what it is |
|---|---|
| `registry/<pid>.json` | a session registry directory, the shape `~/.claude/sessions/` holds |
| `panes.json` | a captured `wezterm cli list --format json` listing |
| `golden.jsonl` | one row per case, with the pane and the refusal line the Python returns |
| `capture.py` | the generator that writes all three |

`golden.jsonl` is generated, never hand-written: `capture.py` imports the reference
module through importlib (hyphenated filename) and calls its `pane_for_maps` with the
same inputs the Go test builds, so a row's `want_pane` / `want_reason` are the
Python's own answers rather than a transcription of them. A failed pane read is the
module's `None` plus `module._pane_read_failure` set to `PANE_FAIL_TIMEOUT` /
`PANE_FAIL_UNREADABLE`, so both refusal texts are captured from the code that writes
them.

Regenerate after any change to the reference:

```
python3 -I pkg/sweepgate/testdata/panefor/capture.py "$PWD"
```

The listing keeps a real capture's structure (`window_id`, `tab_id`, `pane_id`,
`workspace`, `size`, `title`, `cwd`, the cursor fields, `tab_title`,
`window_title`, `is_active`, `is_zoomed`, `tty_name`) with neutral titles. The live
capture's titles are internal session names; `pane_for` reads only `pane_id` and
`title`, so nothing it decides on is lost by replacing them.
