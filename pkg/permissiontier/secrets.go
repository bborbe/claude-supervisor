// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package permissiontier

import (
	"path"
	"strings"
)

// secretCommands are the programs whose whole job is to print a credential.
var secretCommands = map[string]bool{
	"teamvault": true, "teamvault-cli": true, "op": true, "pass": true,
	"vault": true, "aws-vault": true, "printenv": true,
}

// SecretCmdForm returns "secret" when the command is one whose output is a credential, or "".
func SecretCmdForm(argv []string) string {
	if len(argv) == 0 {
		return ""
	}
	name := path.Base(argv[0])
	if secretCommands[name] {
		return "secret"
	}
	if name == "security" {
		for _, arg := range argv[1:] {
			if strings.HasPrefix(arg, "find-") || strings.HasPrefix(arg, "dump-") ||
				strings.HasPrefix(arg, "export") {
				return "secret"
			}
		}
	}
	// `env`/`env -i`/`env -u X` with NO command operand dumps the environment; options are not
	// a command. A real operand is a wrapper, handled by SegmentWords.
	if name == "env" {
		hasOperand := false
		for _, arg := range argv[1:] {
			if strings.HasPrefix(arg, "-") || envPattern.MatchString(arg) {
				continue
			}
			hasOperand = true
			break
		}
		if !hasOperand {
			return "secret"
		}
	}
	return ""
}
