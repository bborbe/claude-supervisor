# testdata/jump

Golden fixtures for the Go port of `scripts/jump.py` (`pkg/jump`, `claude-wrapper jump`).

Every `golden.json` here was produced by calling the Python implementation in
`scripts/jump.py` through `capture.py` — never by hand and never from Go output. The
Python script and `scripts/tests/test_jump.py` were deleted with the port; to re-capture
against a revision that still carries the script:

    git worktree add /tmp/jump-ref 83d50d8d1
    JUMP_PYTHON_REFERENCE=/tmp/jump-ref/scripts/jump.py python3 testdata/jump/capture.py

`pkg/jump/jump_test.go` replays every case: each JSONL line carries `group`, `case`,
`input` and `golden` (`input` in, `golden` compared).
