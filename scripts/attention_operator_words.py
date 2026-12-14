#!/usr/bin/env python3
"""The one operator-word table, shared by the census and the placement probe.

A card whose payload or option labels carry one of these words asks for a decision the
standing rules reserve to the operator: a merge, a deploy / apply, a release, a secret
or credential, prod, a live trade, a TDR ack, or an `approve:` verb. Two instruments
read the same set:

  * the Go `pkg/cardcensus` (was `scripts/attention-card-census.py`) — keeps such a card out of `manager-answerable`,
    because a card asking to merge or deploy is not a manager's routine call and
    counting it there measured a bar the routing can never reach (operator's ruling,
    2026-12-03);
  * the Personal vault's `.claude/scripts/attention-placement.py` — places a worker
    `pick` carrying one of these words at the operator instead of the manager.

⚠️ One table, two readers. Neither instrument may re-type this list: a second copy
drifts silently and the two then disagree about the same card. The placement probe
loads this module; the Go `pkg/operatorwords` mirrors the same pattern and its own
tests pin the Go copy.
"""

import re

OPERATOR_WORD_PATTERN = (
    r"\b(prod|production|deploy|make apply|make buca|merge|release|delete|force|secret|"
    r"credential|token|live trade|TDR|approve:)\b"
)

OPERATOR_WORDS = re.compile(OPERATOR_WORD_PATTERN, re.I)
