// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package whoneedsme

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/golang/glog"

	"github.com/bborbe/claude-supervisor/pkg/paneclient"
)

// progName is the command name argparse printed as the error prefix.
const progName = "who-needs-me"

// usageLine is the one-line usage printed on an argument error.
const usageLine = "usage: who-needs-me [-h] [--jump PANE]\n"

// helpText is the `-h` / `--help` answer.
const helpText = usageLine + "\noptions:\n" +
	"  -h, --help   show this help message and exit\n" +
	"  --jump PANE  activate this WezTerm pane and exit\n"

// activateTimeout is the retired script's `_wrapper_post(..., 20)` timeout.
const activateTimeout = 20 * time.Second

// parseResult is what the argparse-like parser answers.
type parseResult struct {
	jump    string
	jumpSet bool
	help    bool
	errMsg  string
}

// Run executes `claude-wrapper who-needs-me`.
func Run(ctx context.Context, argv []string, stdout, stderr io.Writer) int {
	parsed := parseArgs(argv)
	if parsed.help {
		fmt.Fprint(stdout, helpText)
		return 0
	}
	if parsed.errMsg != "" {
		fmt.Fprint(stderr, usageLine)
		fmt.Fprintf(stderr, "%s: error: %s\n", progName, parsed.errMsg)
		return 2
	}
	if !parsed.jumpSet || parsed.jump == "" {
		fmt.Fprint(stderr, usageLine)
		fmt.Fprintf(stderr, "%s: error: no arguments — use --jump PANE\n", progName)
		return 2
	}
	return jump(ctx, parsed.jump, stderr)
}

// jump posts the pane-activate route and prints the retired script's lines on
// failure.
func jump(ctx context.Context, pane string, stderr io.Writer) int {
	base := paneclient.FromEnv().BaseURL()
	if base == "" {
		base = paneclient.DefaultBaseURL
	}
	url := base + "/api/1.0/panes/" + pane + "/activate"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, url, nil)
	if err != nil {
		fmt.Fprintf(stderr, "❌ activate pane %s failed: %v\n", pane, err)
		return 1
	}
	client := &http.Client{Timeout: activateTimeout}
	start := time.Now()
	response, err := client.Do(request)
	if err != nil {
		glog.V(2).Infof("pane activate pane=%s elapsed_ms=%d err=%v",
			pane, time.Since(start).Milliseconds(), err)
		fmt.Fprintf(stderr, "❌ activate pane %s failed: %v\n", pane, err)
		return 1
	}
	defer func() { _ = response.Body.Close() }()
	glog.V(2).Infof("pane activate pane=%s status=%d elapsed_ms=%d",
		pane, response.StatusCode, time.Since(start).Milliseconds())
	body, _ := io.ReadAll(response.Body)
	if response.StatusCode != http.StatusOK {
		fmt.Fprintf(stderr, "❌ activate pane %s answered %d: %s\n",
			pane, response.StatusCode, strings.TrimSpace(string(body)))
		return 1
	}
	return 0
}

// parseArgs mirrors argparse for the one retained flag and -h/--help.
func parseArgs(argv []string) parseResult {
	result := parseResult{}
	unrecognized := make([]string, 0)
	afterDash := false
	for index := 0; index < len(argv); index++ {
		arg := argv[index]
		if afterDash {
			unrecognized = append(unrecognized, arg)
			continue
		}
		if arg == "--" {
			unrecognized = append(unrecognized, arg)
			afterDash = true
			continue
		}
		if strings.HasPrefix(arg, "--") {
			next, consumed, done := parseLongArg(argv, index, &result)
			if done {
				return result
			}
			if consumed {
				index = next
				continue
			}
			unrecognized = append(unrecognized, arg)
			continue
		}
		if strings.HasPrefix(arg, "-") && arg != "-" {
			if arg == "-h" {
				result.help = true
				return result
			}
			unrecognized = append(unrecognized, arg)
			continue
		}
		unrecognized = append(unrecognized, arg)
	}
	if len(unrecognized) > 0 {
		result.errMsg = "unrecognized arguments: " + strings.Join(unrecognized, " ")
	}
	return result
}

// parseLongArg handles one --long option; it returns the new argv index when it
// consumed a following value, and done=true when parsing must stop.
func parseLongArg(argv []string, index int, result *parseResult) (int, bool, bool) {
	arg := argv[index]
	name, value, hasValue := cutLong(arg)
	matched, ok := matchLongOption(name)
	if !ok {
		return index, false, false
	}
	switch matched {
	case "help":
		if hasValue {
			result.errMsg = fmt.Sprintf("argument --help: ignored explicit argument '%s'", value)
			return index, false, true
		}
		result.help = true
		return index, false, true
	case "jump":
		if !hasValue {
			if index+1 >= len(argv) || optionLike(argv[index+1]) {
				result.errMsg = "argument --jump: expected one argument"
				return index, false, true
			}
			index++
			value = argv[index]
		}
		result.jump = value
		result.jumpSet = true
		return index, true, false
	}
	return index, false, false
}

// cutLong splits `--name=value` into its name and value.
func cutLong(arg string) (string, string, bool) {
	body := strings.TrimPrefix(arg, "--")
	if name, value, ok := strings.Cut(body, "="); ok {
		return name, value, true
	}
	return body, "", false
}

// matchLongOption resolves a long option by exact name or unique prefix.
func matchLongOption(name string) (string, bool) {
	if name == "" {
		return "", false
	}
	candidates := make([]string, 0)
	for _, option := range []string{"help", "jump"} {
		if option == name {
			return option, true
		}
		if strings.HasPrefix(option, name) {
			candidates = append(candidates, option)
		}
	}
	if len(candidates) == 1 {
		return candidates[0], true
	}
	return "", false
}

// optionLike mirrors argparse's test for whether a token is an option rather
// than a negative-number value.
func optionLike(token string) bool {
	if token == "--" || token == "-" {
		return true
	}
	if strings.HasPrefix(token, "--") {
		return true
	}
	if len(token) > 1 && token[0] == '-' {
		r, _ := utf8.DecodeRuneInString(token[1:])
		return !(unicode.IsDigit(r) || r == '.')
	}
	return false
}
