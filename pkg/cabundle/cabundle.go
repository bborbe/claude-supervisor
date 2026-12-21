// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

// Package cabundle resolves the CA bundle path the Python attention-store clients pass
// to `ssl.create_default_context(cafile=…)` — the Go home of the former
// `scripts/store-tls.py` resolver.
//
// A python.org Python ships no CA bundle, so `urllib` rejects every HTTPS certificate
// before the request is sent (`CERTIFICATE_VERIFY_FAILED`). Go's own TLS uses the system
// roots; this answers for the Python callers, which read the path from
// `claude-wrapper ca-bundle`.
package cabundle

import (
	"crypto/x509"
	"os"
)

// CandidatePaths are the platform CA bundle locations, in resolution order: macOS,
// Debian/Ubuntu, and RHEL respectively.
var CandidatePaths = []string{
	"/etc/ssl/cert.pem",
	"/etc/ssl/certs/ca-certificates.crt",
	"/etc/pki/tls/certs/ca-bundle.crt",
}

// Resolve returns the first candidate that exists and parses to at least one
// certificate, or "" when none does.
//
// Resolution order, first hit wins: `$SSL_CERT_FILE` (the caller's explicit choice), then
// the platform bundle paths. "Parses to at least one certificate" is the test, never "a
// path exists": a bundle that exists but parses to zero certificates would leave the
// original CERTIFICATE_VERIFY_FAILED in place, a silent no-op indistinguishable from the
// bug it was meant to cure.
func Resolve(getenv func(string) string) string {
	if env := getenv("SSL_CERT_FILE"); env != "" && parses(env) {
		return env
	}
	for _, path := range CandidatePaths {
		if parses(path) {
			return path
		}
	}
	return ""
}

// parses reports whether path is readable and parses to at least one certificate.
func parses(path string) bool {
	body, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	pool := x509.NewCertPool()
	return pool.AppendCertsFromPEM(body)
}
