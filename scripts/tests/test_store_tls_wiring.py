#!/usr/bin/env python3
"""Every attention-store client must wire the shared TLS resolver into its requests.

A mocked `urlopen` that accepts `**kwargs` is what let `context=` disappear
quietly before: the fakes accept the argument and none inspects it, so deleting
the kwarg from a call site leaves the suite green. These assertions read the
client sources and fail when a converted client stops passing `context=` — one
assertion per client, so a single dropped kwarg names the script that dropped
it.

They also pin the one-module claim: the resolver lives in `scripts/store-tls.py`
and no client carries a copy.
"""

import ast
import os
import unittest

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS = os.path.dirname(_HERE)

#: Every attention-store client converted to the shared resolver.
CLIENTS = (
    "attention-ask.py",
    "attention-card-census.py",
    "attention-card-lookup.py",
    "attention-store.py",
    "closer-gate-lint.py",
    "gate-admit.py",
    "gate-answer-check.py",
    "next-focus-answer.py",
    "operator-ask-card.py",
    "pod-attention.py",
    "reap-idle-headless.py",
    "restart-precheck.py",
    "session-liveness.py",
    "session-role.py",
    "spawn-ledger.py",
    "who-needs-me.py",
)

#: Clients whose request goes through an opener rather than `urlopen`.
OPENER_CLIENTS = ("manager-menu-guard.py",)


def _source(filename):
    with open(os.path.join(_SCRIPTS, filename), encoding="utf-8") as fh:
        return fh.read()


def _tree(filename):
    path = os.path.join(_SCRIPTS, filename)
    return ast.parse(_source(filename), filename=path)


def _urlopen_calls(tree):
    calls = []
    for node in ast.walk(tree):
        if isinstance(node, ast.Call):
            func = node.func
            if isinstance(func, ast.Attribute) and func.attr in ("urlopen", "open"):
                calls.append(node)
    return calls


def _has_kw(call, name):
    return any(kw.arg == name for kw in call.keywords)


class StoreTlsWiringTest(unittest.TestCase):
    def test_each_client_loads_the_shared_resolver(self):
        for filename in CLIENTS:
            with self.subTest(script=filename):
                tree = _tree(filename)
                source = _source(filename)
                self.assertIn("store-tls.py", source, filename)
                self.assertIn("store_tls", source, filename)

    def test_each_client_passes_context_to_urlopen(self):
        for filename in CLIENTS:
            with self.subTest(script=filename):
                tree = _tree(filename)
                calls = _urlopen_calls(tree)
                self.assertTrue(calls, f"{filename}: no urlopen call found")
                for call in calls:
                    self.assertTrue(
                        _has_kw(call, "context"),
                        f"{filename}:{call.lineno} urlopen without context=",
                    )

    def test_each_client_reaches_the_resolver(self):
        for filename in CLIENTS:
            with self.subTest(script=filename):
                source = _source(filename)
                self.assertIn("_ssl_context()", source, filename)

    def test_the_opener_client_uses_the_resolver(self):
        for filename in OPENER_CLIENTS:
            with self.subTest(script=filename):
                source = _source(filename)
                self.assertIn("HTTPSHandler(context=store_tls._ssl_context())", source)

    def test_the_resolver_exists_in_exactly_one_file(self):
        found = []
        for filename in sorted(os.listdir(_SCRIPTS)):
            if not filename.endswith(".py"):
                continue
            source = _source(filename)
            if "def _ssl_context(" in source:
                found.append(filename)
        self.assertEqual(["store-tls.py"], found)


if __name__ == "__main__":
    unittest.main()
