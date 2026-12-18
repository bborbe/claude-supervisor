// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package delivermessage

import "strings"

// usageLine is the argparse usage line the Python printed. The program name is
// rewritten to the Go subcommand in tests where the fixture scrubs it.
const usageLine = "usage: deliver-message.py [-h] --session-id SESSION_ID (--text TEXT |\n                          --answer REQUEST_ID) [--behavior {allow,deny}]\n                          [--message MESSAGE] [--nudge] [--dry-run]\n"

const helpText = "usage: deliver-message.py [-h] --session-id SESSION_ID (--text TEXT |\n                          --answer REQUEST_ID) [--behavior {allow,deny}]\n                          [--message MESSAGE] [--nudge] [--dry-run]\n\nDeliver one message or one gate answer to a live session, addressed by SESSION\nID.\n\noptions:\n  -h, --help            show this help message and exit\n  --session-id SESSION_ID\n                        the session uuid to deliver to\n  --text TEXT           a message to hand the running worker as one turn\n  --answer REQUEST_ID   release the gate on this request id\n  --behavior {allow,deny}\n                        required with --answer\n  --message MESSAGE     the text carried with an answer\n  --nudge               use the fire-and-forget REST route instead of a real\n                        turn (see the docstring)\n  --dry-run             resolve the channel and print the verdict, delivering\n                        nothing\n\nReach \u2014 which sessions this script delivers to: 1. wrapper roster \u2014 a session\nin GET /api/1.0/sessions takes the wrapper's own route, and --text needs that\nrow to carry the `message` control; 2. list_agents only \u2014 a session the\nwrapper roster does not hold but the daemon's MCP list_agents does (a live tab\nmanager is this case) takes the send_agent_message fallback, and is delivered\nonly when the hand-back says sent/delivered; 3. local pane \u2014 when the daemon's\nsend_agent_message refuses a live local tab it holds no spawn-ledger row for\n(the operator-kept Fleet Manager is the case), the message is typed into the\nsession's WezTerm pane (registry pid -> tty -> pane), delivered only when the\npane shows the echoed message with a prompt glyph below it; 4. neither roster\nand no pane \u2014 a session in none of these is refused, exit 1, with a REFUSED:\nline. --answer and --nudge have no fallback: they still refuse a session\nabsent from the wrapper roster.\n"

type parsedArgs struct {
	help      bool
	sessionID string
	text      string
	answer    string
	answerSet bool
	behavior  string
	message   string
	nudge     bool
	dryRun    bool
}

//nolint:funlen,gocognit // mirrors argparse's token loop.
func parseArgs(argv []string) (parsedArgs, string) {
	var args parsedArgs
	modeSeen := ""
	for i := 0; i < len(argv); i++ {
		token := argv[i]
		if token == "-h" || token == "--help" {
			args.help = true
			return args, ""
		}
		name := token
		value := ""
		hasValue := false
		if strings.HasPrefix(token, "--") {
			if eq := strings.IndexByte(token, '='); eq >= 0 {
				name = token[:eq]
				value = token[eq+1:]
				hasValue = true
			}
		}
		switch name {
		case "--nudge":
			args.nudge = true
		case "--dry-run":
			args.dryRun = true
		case "--session-id", "--text", "--answer", "--behavior", "--message":
			if !hasValue {
				if i+1 >= len(argv) {
					return args, "argument " + name + ": expected one argument"
				}
				i++
				value = argv[i]
			}
			switch name {
			case "--session-id":
				args.sessionID = value
			case "--text":
				if modeSeen == "--answer" {
					return args, "argument --text: not allowed with argument --answer"
				}
				modeSeen = "--text"
				args.text = value
			case "--answer":
				if modeSeen == "--text" {
					return args, "argument --answer: not allowed with argument --text"
				}
				modeSeen = "--answer"
				args.answerSet = true
				args.answer = value
			case "--behavior":
				if value != "allow" && value != "deny" {
					return args, "argument --behavior: invalid choice: '" + value +
						"' (choose from 'allow', 'deny')"
				}
				args.behavior = value
			case "--message":
				args.message = value
			}
		default:
			if strings.HasPrefix(token, "-") {
				return args, "unrecognized arguments: " + token
			}
			return args, "unrecognized arguments: " + token
		}
	}
	if args.sessionID == "" {
		// argparse checks the required --session-id before the mode group when both are missing.
		hasSession := false
		for _, token := range argv {
			if token == "--session-id" || strings.HasPrefix(token, "--session-id=") {
				hasSession = true
			}
		}
		if !hasSession {
			return args, "the following arguments are required: --session-id"
		}
	}
	if modeSeen == "" {
		return args, "one of the arguments --text --answer is required"
	}
	return args, ""
}
