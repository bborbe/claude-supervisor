// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package check

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

const (
	// checkboxRegexDriftReader is the reader file carrying the hand-copied regex.
	checkboxRegexDriftReader = "pkg/goalclosureread/goalclosureread.go"
	// checkboxRegexDriftUpstream is the vault library's storage.CheckboxRegex source,
	// deliberately `master` (not a tag) so the comparison is against what upstream says
	// now. The file moved from bborbe/vault-cli to bborbe/vault when the vault code moved
	// (vault-cli's pkg/storage now holds only alias.go, so the old URL 404s).
	checkboxRegexDriftUpstream = "https://raw.githubusercontent.com/bborbe/vault/master/pkg/storage/base.go"
	// checkboxRegexDriftTimeoutSeconds is the curl --max-time value.
	checkboxRegexDriftTimeoutSeconds = 10
)

var (
	// checkboxRegexDriftLocal matches `checkboxRegex = `…`` — the backtick raw-string body.
	checkboxRegexDriftLocal = regexp.MustCompile("(?m)^\\s*checkboxRegex\\s*=\\s*`([^`]*)`")
	// checkboxRegexDriftRemote matches `CheckboxRegex = regexp.MustCompile(`…`)`.
	checkboxRegexDriftRemote = regexp.MustCompile("(?m)^\\s*CheckboxRegex\\s*=\\s*regexp\\.MustCompile\\(`([^`]*)`\\)")
)

// checkboxRegexDriftFetch fetches the upstream source. It is a package variable so tests can
// inject a response instead of reaching the network (the Python module's module-level `fetch`).
var checkboxRegexDriftFetch = checkboxRegexDriftCurlFetch

// batch10NormalizeNewlines reproduces Python's universal-newline decoding in text mode:
// CRLF and lone CR become LF.
func batch10NormalizeNewlines(text string) string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	return strings.ReplaceAll(text, "\r", "\n")
}

// checkboxRegexDriftCurlFetch runs curl with the same flags as the Python script: `-q` first
// so ~/.curlrc cannot inject `--insecure`, and `--proto`/`--proto-redir` pin the request and
// any redirect to HTTPS. A non-zero exit is reported with curl's stderr (trimmed), or
// `curl exited N` when curl printed nothing.
func checkboxRegexDriftCurlFetch(url string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "curl",
		"-q",
		"-fsSL",
		"--proto", "=https",
		"--proto-redir", "=https",
		"--max-time", strconv.Itoa(checkboxRegexDriftTimeoutSeconds),
		url,
	)
	out, err := cmd.Output()
	if err != nil {
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) {
			msg := strings.TrimSpace(string(exitErr.Stderr))
			if msg == "" {
				msg = fmt.Sprintf("curl exited %d", exitErr.ExitCode())
			}
			return "", errors.New(msg)
		}
		return "", err
	}
	return string(out), nil
}

// runCheckboxRegexDrift ports scripts/check-checkbox-regex-drift.py:
// pkg/goalclosureread's checkboxRegex must stay byte-identical to vault-cli's
// storage.CheckboxRegex. Fails closed when either side cannot be read.
func runCheckboxRegexDrift(root string, args []string, stdout, stderr io.Writer) int {
	readerPath := filepath.Join(root, filepath.FromSlash(checkboxRegexDriftReader))
	readerName := filepath.Base(readerPath)
	localText, err := os.ReadFile(readerPath)
	if err != nil {
		fmt.Fprintf(stderr, "checkbox-regex-drift FAILED: cannot read %s — %v\n", readerName, err)
		return 1
	}
	local := checkboxRegexDriftLocal.FindStringSubmatch(batch10NormalizeNewlines(string(localText)))
	if local == nil {
		fmt.Fprintf(stderr,
			"checkbox-regex-drift FAILED: no `checkboxRegex = `...`` in %s — the mirror moved or was renamed\n",
			readerName)
		return 1
	}

	remoteText, err := checkboxRegexDriftFetch(checkboxRegexDriftUpstream)
	if err != nil {
		fmt.Fprintf(stderr,
			"checkbox-regex-drift FAILED: cannot read the upstream regex, so drift cannot be ruled out — %v\n",
			err)
		fmt.Fprintf(stderr, "  upstream: %s\n", checkboxRegexDriftUpstream)
		return 1
	}
	remote := checkboxRegexDriftRemote.FindStringSubmatch(batch10NormalizeNewlines(remoteText))
	if remote == nil {
		fmt.Fprintln(stderr,
			"checkbox-regex-drift FAILED: upstream carries no `CheckboxRegex = regexp.MustCompile(`...`)` — the literal moved or was renamed")
		fmt.Fprintf(stderr, "  upstream: %s\n", checkboxRegexDriftUpstream)
		return 1
	}

	if local[1] != remote[1] {
		fmt.Fprintln(stderr, "checkbox-regex-drift FAILED: the copy has drifted from its source")
		fmt.Fprintf(stderr, "  checkboxRegex (pkg/goalclosureread/goalclosureread.go): %s\n", local[1])
		fmt.Fprintf(stderr, "  storage.CheckboxRegex (vault-cli):        %s\n", remote[1])
		fmt.Fprintln(stderr, "  Update checkboxRegex to match, or update vault-cli if the change is intended.")
		return 1
	}

	fmt.Fprintln(stdout, "  checkbox-regex-drift ok: checkboxRegex matches vault-cli's storage.CheckboxRegex")
	return 0
}
