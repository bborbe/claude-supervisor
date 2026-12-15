#!/usr/bin/env python3
"""Tests for scripts/store-tls.py — the shared attention-store TLS resolver.

The resolver was extracted from `attention-ask.py` so every attention-store
client inherits the same trust decision. These cases are the resolver's own
tests, moved with it: a python.org build trusts nothing, so HTTPS needs a
bundle from somewhere.

`ssl.get_default_verify_paths()` returns None for both `cafile` and `capath`
on that build, and `urlopen` then rejects every certificate with
`CERTIFICATE_VERIFY_FAILED` before the request is sent. The store's chain is
fine — `curl` and `openssl` both validate it — so the failure reads as a bad
server certificate and is a missing trust store.

The first case is the backwards-compatibility claim: a machine whose
interpreter already carries a bundle keeps its own default untouched, and
every other case pins one step of the resolution order.
"""

import importlib.util
import os
import sys
import unittest
from unittest import mock

_HERE = os.path.dirname(os.path.abspath(__file__))
_SCRIPTS_DIR = os.path.dirname(_HERE)
_SCRIPT = os.path.join(_SCRIPTS_DIR, "store-tls.py")

_spec = importlib.util.spec_from_file_location("store_tls", _SCRIPT)
store_tls = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(store_tls)


class SslContextTest(unittest.TestCase):
    """The resolver's resolution order, pinned step by step."""

    def _resolve(
        self,
        *,
        default_roots=("root",),
        env=None,
        certifi=None,
        existing=(),
        unreadable=(),
        certless=(),
    ):
        """Run `_ssl_context()` against a fake filesystem and a fake ssl.

        `default_roots` is what the interpreter's own default context loads —
        an empty tuple models the python.org build, whose compiled-in bundle is
        reported but absent. Returns `(context_or_None, tried)`, where `tried`
        is every `cafile` handed to `create_default_context`, in order; the
        sequence is the resolution order the fall-through cases assert on.
        """
        tried = []

        def fake_create(cafile=None):
            if cafile is None:  # the probe of the interpreter's own default
                return mock.Mock(get_ca_certs=lambda: list(default_roots))
            tried.append(cafile)
            if cafile in unreadable:
                raise OSError("cannot read bundle")
            loaded = [] if cafile in certless else ["root"]
            return mock.Mock(get_ca_certs=lambda: loaded)

        env = dict(env or {})
        env.setdefault("SSL_CERT_FILE", "")
        modules = {"certifi": None}
        if certifi is not None:
            modules["certifi"] = mock.Mock(where=lambda: certifi)

        with mock.patch.dict(os.environ, env, clear=False):
            with mock.patch.object(
                store_tls.ssl, "create_default_context", fake_create
            ):
                with mock.patch.object(
                    store_tls.os.path, "exists", lambda p: p in existing
                ):
                    with mock.patch.dict(sys.modules, modules):
                        result = store_tls._ssl_context()
        return result, tried

    def test_a_working_default_is_left_alone(self):
        result, tried = self._resolve(default_roots=("root",))
        self.assertIsNone(result)
        self.assertEqual(tried, [])

    def test_a_reported_but_rootless_default_falls_through(self):
        """The python.org macOS trap: a default that is *reported*, not working.

        `get_default_verify_paths()` names the compiled-in OpenSSL bundle, which
        on that build does not exist until `Install Certificates.command` runs.
        Trusting the report would return the default, `urlopen` would use the
        same dead path, and the original `CERTIFICATE_VERIFY_FAILED` would
        persist with no sign the fix did nothing.
        """
        result, tried = self._resolve(
            default_roots=(), existing=("/etc/ssl/cert.pem",)
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/etc/ssl/cert.pem"])

    def test_ssl_cert_file_wins_over_every_other_source(self):
        result, tried = self._resolve(
            default_roots=(),
            env={"SSL_CERT_FILE": "/custom/bundle.pem"},
            certifi="/certifi/cacert.pem",
            existing=("/custom/bundle.pem", "/etc/ssl/cert.pem"),
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/custom/bundle.pem"])

    def test_certifi_is_used_when_the_caller_sets_nothing(self):
        result, tried = self._resolve(
            default_roots=(),
            certifi="/certifi/cacert.pem",
            existing=("/certifi/cacert.pem", "/etc/ssl/cert.pem"),
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/certifi/cacert.pem"])

    def test_the_platform_bundle_is_the_last_resort(self):
        result, tried = self._resolve(
            default_roots=(), existing=("/etc/ssl/cert.pem",)
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/etc/ssl/cert.pem"])

    def test_no_bundle_anywhere_keeps_the_loud_failure(self):
        result, tried = self._resolve(default_roots=())
        self.assertIsNone(result)
        self.assertEqual(tried, [])

    def test_a_stale_ssl_cert_file_falls_through_to_the_platform_bundle(self):
        """An env var naming a path that is not there must not become the answer.

        `create_default_context(cafile=...)` raises on a missing file, and the
        caller catches `OSError` and reports a transport failure — so a stale
        variable would turn a working machine into a failing one. Falling
        through keeps the resolver's promise: the caller named a preference, not
        a requirement.
        """
        result, tried = self._resolve(
            default_roots=(),
            env={"SSL_CERT_FILE": "/gone/bundle.pem"},
            existing=("/etc/ssl/cert.pem",),
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/etc/ssl/cert.pem"])

    def test_a_bundle_that_parses_to_zero_roots_falls_through(self):
        """An existing bundle with no certificates is a silent no-op, not a fix.

        This is the failure the existence check cannot see: the path is there,
        `create_default_context` succeeds, and the context carries no trust
        anchors — so the original `CERTIFICATE_VERIFY_FAILED` persists and looks
        exactly like the bug this change was written to cure.
        """
        result, tried = self._resolve(
            default_roots=(),
            env={"SSL_CERT_FILE": "/empty/bundle.pem"},
            existing=("/empty/bundle.pem", "/etc/ssl/cert.pem"),
            certless=("/empty/bundle.pem",),
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/empty/bundle.pem", "/etc/ssl/cert.pem"])

    def test_an_unreadable_bundle_falls_through(self):
        result, tried = self._resolve(
            default_roots=(),
            env={"SSL_CERT_FILE": "/locked/bundle.pem"},
            existing=("/locked/bundle.pem", "/etc/ssl/cert.pem"),
            unreadable=("/locked/bundle.pem",),
        )
        self.assertIsNotNone(result)
        self.assertEqual(tried, ["/locked/bundle.pem", "/etc/ssl/cert.pem"])


if __name__ == "__main__":
    unittest.main()
