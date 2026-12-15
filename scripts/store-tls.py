#!/usr/bin/env python3
"""The one TLS context every attention-store client passes to `urlopen`.

A python.org Python ships no CA bundle, so `ssl.get_default_verify_paths()`
returns None for both `cafile` and `capath` and `urllib` rejects every
certificate before the request is sent:

    [SSL: CERTIFICATE_VERIFY_FAILED] unable to get local issuer certificate

That reads as a bad server certificate and is not one — the chain validates
under `curl` and `openssl s_client`, and the store answers normally once a
bundle is supplied. It went unnoticed for as long as every store was
`http://localhost`, where no TLS is involved.

This module is the single home for the resolver: `attention-ask.py` first
carried it, and every other attention-store client loads it through the repo's
`_load()` convention instead of copying it. A new client that talks to the
store should load this module and pass `context=store_tls._ssl_context()` to
its `urlopen` call.

Resolution order, first hit wins: `$SSL_CERT_FILE` (the caller's explicit
choice), then `certifi` when installed, then the platform bundle. A fix
inside the client rather than a caller-side env var, because the next caller
will not know to set one.

Returns None when the interpreter's own default context actually loads roots,
so `urlopen` keeps its default and a machine that was working is unchanged.
Also None when no bundle is found anywhere: there is nothing to trust, and
failing loudly beats silently trusting nothing.

⚠️ **"Loaded roots" is the test, never "a path is configured."** A bundle that
exists but parses to zero certificates builds a context with no trust anchors;
the original `CERTIFICATE_VERIFY_FAILED` then persists and the fix is a silent
no-op, indistinguishable from the bug it was meant to cure. The same trap sits
on the interpreter's own default: `get_default_verify_paths()` reports the
**compiled-in** OpenSSL paths, not paths that were checked — a python.org macOS
build names a `cert.pem` under its framework that does not exist until
`Install Certificates.command` has run. So the default is probed by building it
and counting its roots, and only a default that really trusts something is
accepted. Each fallback candidate is validated the same way and a dud falls
through to the next rather than being returned.
"""

from __future__ import annotations

import os
import ssl

# Where a platform keeps its CA bundle when the interpreter knows of none.
# macOS, Debian/Ubuntu, and RHEL respectively.
CA_BUNDLE_PATHS = (
    "/etc/ssl/cert.pem",
    "/etc/ssl/certs/ca-certificates.crt",
    "/etc/pki/tls/certs/ca-bundle.crt",
)


def _ssl_context():
    """An SSL context that can verify a certificate, or None to keep the default.

    See the module docstring for the resolution order and why the default is
    probed by loaded roots rather than trusted from `get_default_verify_paths()`.
    """
    if _default_context_loads_roots():
        return None
    for cafile in _ca_bundle_candidates():
        if not os.path.exists(cafile):
            continue
        try:
            context = ssl.create_default_context(cafile=cafile)
        except OSError:
            continue
        if context.get_ca_certs():
            return context
    return None


def _default_context_loads_roots():
    """Whether the interpreter's own default context trusts any certificate.

    Probed rather than inferred from `get_default_verify_paths()`: that reports
    what OpenSSL was *compiled* to use, and a reported path may not exist.
    """
    try:
        context = ssl.create_default_context()
    except OSError:
        return False
    return bool(context.get_ca_certs())


def _ca_bundle_candidates():
    """The bundle paths to try, in the caller's order of intent."""
    env = os.environ.get("SSL_CERT_FILE") or ""
    if env:
        yield env
    try:
        import certifi

        yield certifi.where()
    except ImportError:
        pass
    yield from CA_BUNDLE_PATHS
