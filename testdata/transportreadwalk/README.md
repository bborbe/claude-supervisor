# transport-read-walk parity fixture

Captured from `scripts/transport-read-walk.py` before it is ported, so the Go
equivalent can be asserted byte-for-byte rather than "looks right".

## Files

| File | What it is |
|---|---|
| `corpus/` | A synthetic `scripts/` directory — the walk enumerates every `.py` beside itself, so a fixture taken against the live `scripts/` would change whenever any unrelated script is added or removed. It includes `corpus/transport-read-walk.py`, a copy of the script itself: the walk parses itself too, so its own functions and edges are part of the captured output. |
| `capture.py` | Re-runs the Python over a temp copy of the corpus and rewrites `fixtures.json`. After `scripts/transport-read-walk.py` is deleted, the corpus copy is the reference. |
| `fixtures.json` | One case per output shape: `text`, `json`, and a `refusal-unknown-flag` case that argparse owns (exit 2). |

## What the corpus exercises

- **Two seeds**, one per transport `argv[0]` — `mod_panes.py:wezterm_panes` (`wezterm`) and `mod_ps.py:process_table` (`ps`).
- **A same-module edge** — `mod_panes.py:panes -> mod_panes.py:wezterm_panes`.
- **Cross-module edges through the `_load` alias shape** — `mod_render.py:render -> mod_panes.py:panes`, then `mod_board.py:board -> mod_render.py:render`.
- **Closure to depth 4** — `board_lines` is reached only at `d4`, so a walk that stops after one or two hops fails the fixture rather than passing it.
- **Negative controls** — `mod_plain.py` calls stdlib and one undefined name (`nowhere()`); neither produces an edge. `notes.txt` is not Python and must not be parsed.

## ⚠️ The JSON `edges` array is emitted in Python set-iteration order

`callees()` returns a `set`, so `edges` is built in hash order and `main()` dumps
`--json` **without sorting it**. The text output sorts its edges and is therefore
stable; the JSON output is not, and two runs of the unmodified Python differ in the
order of the `build -> …` self-edges.

The capture pins `PYTHONHASHSEED=0` so the fixture is reproducible. Two consequences
for the Go port:

1. **Text output: byte-identical**, including the sorted edge list.
2. **JSON output: compare order-insensitively.** Pinning the Go port to the
   `PYTHONHASHSEED=0` ordering would be copying an artifact of CPython's hash
   function, not the script's contract. Sort `edges` (and `reached`) before
   comparing, and assert the *set* of edges is equal.

## Re-capture

```bash
python3 -I testdata/transportreadwalk/capture.py
```

It prints one line per case (`name exit=N stdout=N bytes`). Expect `text` exit 0,
`json` exit 0, `refusal-unknown-flag` exit 2.
