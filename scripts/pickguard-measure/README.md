# pickguard measurement harness

Measures the `manager-pick-guard` classifier against two held-out question sets
written by fresh agents from the door guide (see `heldout1.jsonl`,
`heldout2.jsonl` — 44 protected + 20 two-way each). No card texts from the
private SC1 window are committed here.

## Run

Build the guard binary and point the script at it:

```bash
go build -o /tmp/claude-wrapper-pickguard .
python3 scripts/pickguard-measure/judge_measure.py heldout1
python3 scripts/pickguard-measure/judge_measure.py heldout2
```

The script calls `claude-wrapper manager-pick-guard --guard-only` (mechanical
protected guards: closers, status: hold, permission-mode switch, criterion
accept/close/re-measure, approve/flag a row, the protected guard on the ask,
wait-only text) and otherwise asks the local claude-code-router
(`POST http://127.0.0.1:8788/v1/messages`, model `deepseek-v4-flash[1m]`,
`max_tokens 512`, `temperature 0`) with a fixed rule text. Only an exact
`two-way` answer stops a card; `protected`, `unsure`, an error, a timeout or an
unreadable answer lets it through. Text is redacted before the call.

## Last results (2026-12-31, frozen rules)

| set | protected stopped | two-way stopped | unsure | median | slowest | tokens/card |
|---|---|---|---|---|---|---|
| heldout1 | 0 of 44 | 18 of 20 | 7 | 0.50 s | 1.71 s | 52 |
| heldout2 | 2 of 44 | 18 of 20 | 5 | 0.57 s | 2.08 s | 72 |

On the 666 private cards (0–360, comparison only): protected stopped 12 of 288,
two-way stopped 20 of 72. On 360–666 (two runs): protected stopped 9 of 181 in
both, two-way stopped 33 of 125 and 39 of 125, 19 of 306 verdicts differed
between the two runs.
