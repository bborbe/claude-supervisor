# panewake parity fixture

`fixtures.json` is 20 cases captured from `scripts/pane-wake.py` by `capture.py`
before the port, each recording the argv, the fixture inputs (live records, panes, ps
output, screens, attention cards, worker-manager record, manager-liveness state and
manager-quiet verdict) and the byte-exact stdout, stderr and exit code.

`pkg/panewake/panewake_test.go` replays every case against the Go port and asserts
all three byte-identically.

The cases cover every exit-code class (0 / 1 / 2), every skip class (`skip:self`,
`skip:fleet-manager`, `skip:pusher`, `skip:not-live`, `skip:no-pane`,
`skip:open-card`), the guard skips (`skip:sleeping`, `skip:blocked`,
`skip:spinner`, `error:unreadable`), and the send outcomes (`delivered`,
`unverified`, `failed:guard-flipped`, `failed:send-text exit`).

Recapture only against a tree that still carries `scripts/pane-wake.py`:

    python3 testdata/panewake/capture.py
