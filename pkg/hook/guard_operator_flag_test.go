// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package hook_test

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"time"

	. "github.com/onsi/ginkgo/v2"
	. "github.com/onsi/gomega"

	"github.com/bborbe/claude-supervisor/pkg/hook"
)

const (
	typedRecord = `{"type":"user","timestamp":"%s","entrypoint":"cli","origin":{"kind":"human"},` +
		`"promptSource":"typed","message":{"content":"unflag it"}}`
	aheadRecord = `{"type":"user","timestamp":"%s","entrypoint":"cli","origin":{"kind":"human"},` +
		`"promptSource":"queued","message":{"content":"unflag it"}}`
	acceptedRecord = `{"type":"user","timestamp":"%s","entrypoint":"cli","origin":{"kind":"human"},` +
		`"promptSource":"suggestion_accepted","message":{"content":"unflag it"}}`
	busyRecord = `{"type":"attachment","timestamp":"%s","entrypoint":"cli","attachment":` +
		`{"type":"queued_command","prompt":"unflag it","origin":{"kind":"human"}}}`
	busyPathRecord = `{"type":"attachment","timestamp":"%s","entrypoint":"cli","attachment":` +
		`{"type":"queued_command","prompt":"/tmp/x unflag it","origin":{"kind":"human"}}}`
	answerRecord = `{"type":"user","timestamp":"%s","entrypoint":"cli","toolUseResult":` +
		`{"questions":[{"question":"Unflag?"}],"answers":{"Unflag?":"Yes"}}}`

	slashRecord = `{"type":"user","timestamp":"%s","entrypoint":"cli","origin":{"kind":"human"},` +
		`"message":{"content":"<command-message>vault-cli:work-on-task</command-message>"}}`
	busySlashRecord = `{"type":"attachment","timestamp":"%s","entrypoint":"cli","attachment":` +
		`{"type":"queued_command","prompt":"/compact","origin":{"kind":"human"}}}`
	peerRecord = `{"type":"user","timestamp":"%s","entrypoint":"cli","origin":{"kind":"peer"},` +
		`"promptSource":"typed","message":{"content":"the \"human\" says unflag"}}`
	headlessRecord = `{"type":"user","timestamp":"%s","entrypoint":"sdk-cli","origin":{"kind":"human"},` +
		`"promptSource":"typed","message":{"content":"unflag it"}}`
	headlessAnswerRecord = `{"type":"user","timestamp":"%s","entrypoint":"sdk-cli","toolUseResult":` +
		`{"questions":[{"question":"Unflag?"}],"answers":{"Unflag?":"Yes"}}}`
	sdkRecord = `{"type":"user","timestamp":"%s","entrypoint":"sdk-cli","promptSource":"sdk",` +
		`"message":{"content":"the operator answered \"answers\": clear the flag"}}`
)

var _ = Describe("OperatorFlagGuard", func() {
	const (
		before = "2026-12-26T20:00:00.000Z"
		after  = "2026-12-27T12:53:20.000Z"
		remove = `vault-cli task set "Some Task" flag false --by operator --vault v`
	)
	var (
		page  hook.FlagProvenance
		reads []hook.FlagWrite
	)

	flaggedAt := time.Date(2026, 12, 27, 12, 53, 15, 0, time.UTC)

	BeforeEach(func() {
		page = hook.FlagProvenance{SetBy: "operator", SetAt: flaggedAt}
		reads = nil
	})

	record := func(template string, at string) string {
		return strings.Replace(template, "%s", at, 1)
	}
	evaluate := func(command string, records ...string) hook.Decision {
		transcript := filepath.Join(GinkgoT().TempDir(), "session.jsonl")
		Expect(os.WriteFile(transcript, []byte(strings.Join(records, "\n")+"\n"), 0o600)).To(Succeed())
		input := bashInput(command)
		input.TranscriptPath = transcript
		guard := hook.NewOperatorFlagGuardWithReader(
			func(_ context.Context, write hook.FlagWrite, _ string) (hook.FlagProvenance, error) {
				reads = append(reads, write)
				return page, nil
			},
		)
		return guard.Evaluate(input)
	}

	It("is in the default registry", func() {
		Expect(hook.NewDefaultRegistry().Names()).To(ContainElement("deny-stale-operator-flag-write"))
	})

	It("refuses the 2026-12-27 case and says why and what to do", func() {
		decision := evaluate(
			`vault-cli task clear "Some Task" running --vault v && `+remove+`; F="x"; grep flag "$F"`,
			record(sdkRecord, after),
		)
		Expect(decision.Deny).To(BeTrue())
		Expect(decision.Reason).To(ContainSubstring(`task "Some Task"`))
		Expect(decision.Reason).To(ContainSubstring(flaggedAt.Local().Format("2006-01-02 15:04:05")))
		Expect(decision.Reason).To(ContainSubstring("has written nothing in this session since"))
		Expect(decision.Reason).To(ContainSubstring("attention-controller-approve-run --cmd"))
		Expect(reads).To(HaveLen(1))
		Expect(reads[0].Globals).To(Equal([]string{"--vault", "v"}))
	})

	DescribeTable("the operator's word decides a removal",
		func(template string, at string, denied bool) {
			Expect(evaluate(remove, record(template, at)).Deny).To(Equal(denied))
		},
		Entry("typed after the flag", typedRecord, after, false),
		Entry("typed ahead after the flag", aheadRecord, after, false),
		Entry("suggestion accepted after the flag", acceptedRecord, after, false),
		Entry("typed mid-turn after the flag", busyRecord, after, false),
		Entry("a path typed mid-turn after the flag", busyPathRecord, after, false),
		Entry("question answered after the flag", answerRecord, after, false),
		Entry("typed before the flag", typedRecord, before, true),
		Entry("question answered before the flag", answerRecord, before, true),
		Entry("slash command after the flag", slashRecord, after, true),
		Entry("slash command mid-turn after the flag", busySlashRecord, after, true),
		Entry("another session's message", peerRecord, after, true),
		Entry("a headless session", headlessRecord, after, true),
		Entry("a headless session's answer", headlessAnswerRecord, after, true),
		Entry("a spawn prompt", sdkRecord, after, true),
	)

	It("takes the newest word, wherever it stands in the transcript", func() {
		Expect(evaluate(remove, record(typedRecord, after), record(typedRecord, before)).Deny).To(BeFalse())
	})

	It("refuses without a readable transcript", func() {
		input := bashInput(remove)
		input.TranscriptPath = "/does/not/exist"
		guard := hook.NewOperatorFlagGuardWithReader(
			func(context.Context, hook.FlagWrite, string) (hook.FlagProvenance, error) { return page, nil },
		)
		Expect(guard.Evaluate(input).Deny).To(BeTrue())
	})

	It("skips a damaged transcript line", func() {
		Expect(evaluate(remove, `{"human" broken`, record(typedRecord, after)).Deny).To(BeFalse())
	})

	DescribeTable("a removal is refused in every form",
		func(command string) {
			Expect(evaluate(command, record(typedRecord, before)).Deny).To(BeTrue())
		},
		Entry("set false", `vault-cli --vault v task set "A" flag false`),
		Entry("set no", `vault-cli task set A flag No`),
		Entry("set empty", `vault-cli task set A flag ""`),
		Entry("clear", `vault-cli task clear A flag`),
		Entry("clear the provenance", `vault-cli task clear A flag_set_by`),
		Entry("goal", `vault-cli goal set A flag false`),
		Entry("topic", `vault-cli topic clear A flag`),
		Entry("after --", `vault-cli --vault v goal set -- "A" flag false`),
		Entry("overwritten by an agent's flag", `vault-cli task set A flag true`),
		Entry("absolute path", `/opt/homebrew/bin/vault-cli task clear A flag`),
		Entry("in a chain", `cd /tmp && ls; vault-cli task clear A flag | cat`),
		Entry("in a condition", `if [ -f x ]; then vault-cli task clear A flag; fi`),
		Entry("in a substitution", `echo "$(vault-cli task clear A flag)"`),
		Entry("behind env", `env X=1 vault-cli task clear A flag`),
		Entry("behind timeout", `timeout 5 vault-cli task clear A flag`),
		Entry("in bash -c", `bash -lc 'vault-cli task clear A flag'`),
		Entry("in eval", `eval "vault-cli task clear A flag"`),
		Entry("a literal variable", `T="A B"; vault-cli task clear "$T" flag`),
		Entry("quote-split field", `vault-cli task set A "fl""ag" false`),
		Entry("quote-split program", `"vault"-cli task clear A flag`),
		Entry("computed field, the word flag never spelled", `vault-cli task clear A "$k"`),
		Entry("page named after the call", `vault-cli task clear "$T" flag; T=x`),
		Entry("computed program", `$CLI task clear A flag`),
		Entry("computed program with a global flag", `$CLI --vault v task clear A flag`),
		Entry("eval of a computed string", `eval "$X"`),
		Entry("bash -c of a computed string", `bash -c "$X"`),
		Entry("computed shell", `$SHELL -c "$X"`),
		Entry("bash -c behind env", `env X=1 bash -c 'vault-cli task clear A flag'`),
		Entry("bash -c behind sudo", `sudo bash -c 'vault-cli task clear A flag'`),
		Entry("bash -c behind timeout", `timeout 5 bash -c 'vault-cli task clear A flag'`),
		Entry("env -S command string", `env -S 'vault-cli task clear A flag'`),
		Entry("computed env -S command string", `env -S "$X"`),
		Entry("brace-expanded field", `vault-cli task clear A {flag,flag}`),
		Entry("brace-expanded field with a shared suffix", `vault-cli task set A {fl,fl}ag false`),
		Entry("brace-expanded verb", `vault-cli task {set,clear} A flag false`),
		Entry("computed program with an inline global flag", `$CLI --vault=v task clear A flag`),
		Entry("computed program with a short flag", `$CLI -v task clear A flag`),
		Entry("sudo cluster with an argument", `sudo -Eu root vault-cli task clear A flag`),
		Entry("sudo long option with an argument", `sudo --user root vault-cli task clear A flag`),
		Entry("sudo long option with an attached argument", `sudo --user=root vault-cli task clear A flag`),
		Entry("sudo unknown long option", `sudo --frobnicate vault-cli task clear A flag`),
		Entry("xargs long option with an argument", `xargs --max-args 1 vault-cli task clear A flag`),
		Entry("xargs long option with an attached argument", `xargs --max-args=1 vault-cli task clear A flag`),
		Entry("xargs short option with an attached argument", `xargs -n1 vault-cli task clear A flag`),
		Entry("xargs unknown long option", `xargs --frobnicate vault-cli task clear A flag`),
		Entry("heredoc into a shell", "bash <<EOF\nvault-cli task clear A flag\nEOF"),
		Entry("stdin redirection into a shell", `bash < /tmp/script`),
		Entry("here-string into a shell", `sh <<< 'vault-cli task clear A flag'`),
		Entry("bash -cl cluster", `bash -cl 'vault-cli task clear A flag'`),
		Entry("bash -ce cluster", `bash -ce 'vault-cli task clear A flag'`),
		Entry("sh -lc cluster", `sh -lc 'vault-cli task clear A flag'`),
		Entry("setsid long option", `setsid --wait vault-cli task clear A flag`),
		Entry("setsid after --", `setsid -- vault-cli task clear A flag`),
		Entry("setsid short flag", `setsid -w vault-cli task clear A flag`),
		Entry("nohup after --", `nohup -- vault-cli task clear A flag`),
		Entry("unquoted variable as the whole command", `X="vault-cli task clear A flag"; $X`),
		Entry("unquoted variable as the subcommand", `CMD="task clear A flag"; vault-cli $CMD`),
		Entry("unquoted variable as verb and operands", `CMD="clear A flag"; vault-cli task $CMD`),
		Entry("unquoted variable as kind and verb", `K="task clear A flag"; vault-cli $K`),
		Entry("computed kind, missing verb", `vault-cli $CMD`),
		Entry("single-dash flag before the kind", `vault-cli -v task clear A flag`),
		Entry("bare computed program", `$CMD`),
		Entry("computed program with a flag word", `$CMD A flag false`),
		Entry("computed shell -cl cluster", `$SHELL -cl 'vault-cli task clear A flag'`),
		Entry("computed shell -o option", `$SHELL -o pipefail -c 'vault-cli task clear A flag'`),
		Entry("computed shell attached -o", `$SHELL -co pipefail 'vault-cli task clear A flag'`),
		Entry("pipe into bash", `echo 'vault-cli task clear A flag' | bash`),
		Entry("pipe into sh -s", `cat /tmp/x | sh -s`),
		Entry("pipe into a computed program", `echo 'vault-cli task clear A flag' | $SHELL`),
		Entry("env -iS cluster", `env -iS 'vault-cli task clear A flag'`),
		Entry("bash -co cluster", `bash -co pipefail 'vault-cli task clear A flag'`),
		Entry("bash -o pipefail -c", `bash -o pipefail -c 'vault-cli task clear A flag'`),
		Entry("bash -c with a script operand", `bash -c 'vault-cli task clear A flag' x`),
		Entry("bash --rcfile then -c", `bash --rcfile /tmp/rc -c 'vault-cli task clear A flag'`),
		Entry("xargs appends arguments to vault-cli", `echo "A flag" | xargs -n 2 vault-cli task clear`),
		Entry("xargs -I with vault-cli", `echo A | xargs -I{} vault-cli task clear {} flag`),
		Entry("env -S with trailing arguments", `env -S 'vault-cli task clear' A flag`),
		Entry("env -S reading from stdin", `env -S -`),
		Entry("bare env dash", `env - vault-cli task clear A flag`),
		Entry("help-looking value after --", `vault-cli task clear -- -h flag`),
		Entry("glob in the field", `vault-cli task clear A fla?`),
		Entry("glob in the field, bracket", `vault-cli task clear A [f]lag`),
		Entry("alias naming the write", `alias x='vault-cli task clear A flag'; x`),
		Entry("bash /dev/stdin", `bash /dev/stdin <<EOF
vault-cli task clear A flag
EOF`),
		Entry("bash dash operand", `bash - <<EOF
vault-cli task clear A flag
EOF`),
		Entry("--config on the write", `vault-cli --config /tmp/cfg task clear A flag`),
		Entry("cd then a write without --vault", `cd /tmp; vault-cli task clear A flag`),
		Entry("cd then a write with --vault", `cd /tmp; vault-cli --vault v task clear A flag`),
		Entry("watch runs vault-cli", `watch vault-cli task clear A flag`),
		Entry("su -c runs vault-cli", `su -c 'vault-cli task clear A flag'`),
		Entry("flock runs a shell", `flock /tmp/l bash -c 'vault-cli task clear A flag'`),
		Entry("sudo -s command string", `sudo -s 'vault-cli task clear A flag'`),
		Entry("sudo -i command string", `sudo -i 'vault-cli task clear A flag'`),
		Entry("sudo -u root -s command string", `sudo -u root -s 'vault-cli task clear A flag'`),
		Entry("sudo -i with argv", `sudo -i vault-cli task clear A flag`),
		Entry("process substitution script operand", `bash <(echo 'vault-cli task clear A flag')`),
		Entry("find -exec vault-cli", `find . -exec vault-cli task clear A flag \;`),
		Entry("find -exec sh", `find . -exec sh -c 'vault-cli task clear A flag' \;`),
		Entry("source a process substitution", `source <(echo 'vault-cli task clear A flag')`),
		Entry("dot a process substitution", `. <(echo 'vault-cli task clear A flag')`),
		Entry("glob from an unquoted expansion", `X="fla?"; vault-cli task clear A $X`),
		Entry("brace from an unquoted expansion", `X="{flag,flag}"; vault-cli task clear A $X`),
		Entry("heredoc on a compound command", "{ bash; } <<EOF\nvault-cli task clear A flag\nEOF"),
		Entry("cd via command", `command cd /tmp; vault-cli task clear A flag`),
		Entry("cd via builtin", `builtin cd /tmp; vault-cli task clear A flag`),
		Entry("cd via eval", `eval "cd /tmp"; vault-cli task clear A flag`),
		Entry("popd then a write", `popd; vault-cli task clear A flag`),
		Entry("sudo unknown short option", `sudo -Z vault-cli task clear A flag`),
		Entry("fish -C command string", `fish -C 'vault-cli task clear A flag'`),
		Entry("fish --command", `fish --command 'vault-cli task clear A flag'`),
		Entry("find -exec with a computed command", `find . -exec $CMD \;`),
		Entry("alias with a computed value", `alias x="$CMD"; x`),
		Entry("computed shell with a process substitution", `$SHELL <(echo 'vault-cli task clear A flag')`),
		Entry("attached --rcfile=", `bash --rcfile=/tmp/rc -c 'vault-cli task clear A flag'`),
		Entry("attached --init-file=", `bash --init-file=/tmp/rc -c 'vault-cli task clear A flag'`),
		Entry("sudo -s with a heredoc", "sudo -s <<EOF\nvault-cli task clear A flag\nEOF"),
		Entry("pipe into sudo -s", `echo 'vault-cli task clear A flag' | sudo -s`),
		Entry("eval bash with a heredoc", "eval bash <<EOF\nvault-cli task clear A flag\nEOF"),
		Entry("pipe into env -S bash", `echo 'vault-cli task clear A flag' | env -S bash`),
		Entry("xargs -I into bash -c", `echo 'vault-cli task clear A flag' | xargs -I{} bash -c '{}'`),
		Entry("xargs -I custom placeholder into bash -c", `echo 'vault-cli task clear A flag' | xargs -I@ bash -c '@'`),
		Entry("quoted span after an unquoted expansion", `X=a; vault-cli task clear $X"b c" flag`),
		Entry("unknown expansion arity, verb shifted", `vault-cli $X flag false`),
		Entry("unknown expansion as the field", `vault-cli task clear A $X`),
		Entry("bash -c payload starting a stdin shell", "bash -c 'bash' <<EOF\nvault-cli task clear A flag\nEOF"),
		Entry("env -- with an assignment", `env -- FOO=1 vault-cli task clear A flag`),
		Entry("exec -ca NAME", `exec -ca NAME vault-cli task clear A flag`),
		Entry("xargs short cluster with an argument", `xargs -rn 1 vault-cli task clear A flag`),
		Entry("xargs placeholder after a brace", `echo 'vault-cli task clear A flag' | xargs -I{} bash -c '{ {}; }'`),
		Entry("xargs placeholder after a wrapper", `echo 'vault-cli task clear A flag' | xargs -I{} bash -c 'env {}'`),
		Entry("xargs placeholder outside command position", `echo 'vault-cli task clear A flag' | xargs -I{} bash -c 'X={}; eval "$X"'`),
		Entry("computed word before a shell", `$X bash -c 'vault-cli task clear A flag'`),
		Entry("trap naming the write", `trap 'vault-cli task clear A flag' EXIT`),
		Entry("source /dev/stdin", "source /dev/stdin <<EOF\nvault-cli task clear A flag\nEOF"),
		Entry("dot /dev/stdin", ". /dev/stdin <<EOF\nvault-cli task clear A flag\nEOF"),
		Entry("pipe into a computed shell with -s", `echo "$X" | $SHELL -s`),
		Entry("eval then a write without --vault", `eval "$X"; vault-cli task clear A flag`),
		Entry("source then a write without --vault", `source /tmp/x; vault-cli task clear A flag`),
		Entry("fish unknown short option", `fish -X -c 'vault-cli task clear A flag'`),
		Entry("unparseable command naming vault-cli", `vault-cli task get A "`),
		Entry("xargs placeholder into eval", `echo 'vault-cli task clear A flag' | xargs -I{} eval {}`),
		Entry("xargs placeholder into a computed shell", `echo 'vault-cli task clear A flag' | xargs -I{} $SHELL -c '{}'`),
		Entry("xargs --replace=STR into bash -c", `echo 'vault-cli task clear A flag' | xargs --replace=STR bash -c 'STR'`),
		Entry("pipe into a computed shell with an option", `cat /tmp/x | $SHELL -l`),
		Entry("env -C then a write without --vault", `env -C /tmp vault-cli task clear A flag`),
		Entry("sudo -D then a write without --vault", `sudo -D /tmp vault-cli task clear A flag`),
		Entry("dash shell string", `dash -c 'vault-cli task clear A flag'`),
		Entry("heredoc into a shell reading stdin", "bash -s <<EOF\nvault-cli task clear A flag\nEOF"),
		Entry("fish shell string", `fish -c 'vault-cli task clear A flag'`),
		Entry("zsh syntax the bash parser rejects", `vault-cli task clear A flag &|`),
		Entry("unparseable command that still names the write", `vault-cli task clear A flag "`),
		Entry("env unknown long option", `env --frobnicate vault-cli task clear A flag`),
		Entry("timeout unknown long option", `timeout --frobnicate 5 vault-cli task clear A flag`),
		Entry("literal prefix before an unknown expansion", `vault-cli task clear A fla$X`),
		Entry("command alias naming the write", `command alias x='vault-cli task clear A flag'; x`),
		Entry("builtin alias naming the write", `builtin alias x='vault-cli task clear A flag'; x`),
		Entry("bash /dev/fd/N heredoc script", "bash /dev/fd/3 3<<EOF\nvault-cli task clear A flag\nEOF"),
		Entry("time wrapper", `time vault-cli task clear A flag`),
		Entry("time -p wrapper", `time -p vault-cli task clear A flag`),
		Entry("GNU time path", `/usr/bin/time vault-cli task clear A flag`),
		Entry("GNU time with a format", `/usr/bin/time -f %e vault-cli task clear A flag`),
		Entry("GNU time with an attached format", `/usr/bin/time -f%e vault-cli task clear A flag`),
		Entry("GNU time unknown option", `/usr/bin/time -Z vault-cli task clear A flag`),
		Entry("env time wrapper", `env time vault-cli task clear A flag`),
		Entry("command time wrapper", `command time vault-cli task clear A flag`),
		Entry("--help=false on the write", `vault-cli task clear A flag --help=false`),
		Entry("-h=false on the write", `vault-cli task clear A flag -h=false`),
		Entry("computed program with a positional word before a shell", `$CMD 5 bash -c 'vault-cli task clear A flag'`),
		Entry("computed program with a positional word before vault-cli", `$CMD 5 vault-cli task clear A flag`),
		Entry("compound block piped into a computed shell", `{ echo 'vault-cli task clear A flag'; } | $SHELL`),
		Entry("subshell piped into a computed shell", `( echo 'vault-cli task clear A flag' ) | $SHELL`),
		Entry("if piped into a computed shell", `if true; then echo 'vault-cli task clear A flag'; fi | $SHELL`),
		Entry("unknown expansion piped into a computed shell", `{ echo "$X"; } | $SHELL`),
		Entry("clustered env chdir", `env -iC /tmp vault-cli task clear A flag`),
		Entry("clustered sudo chdir", `sudo -iD /tmp vault-cli task clear A flag`),
		Entry("bash /dev/stdin without a redirect", `bash /dev/stdin`),
		Entry("bash /dev/fd/N without a redirect", `bash /dev/fd/63`),
		Entry("bash -s without stdin", `bash -s`),
		Entry("quoted computed page with the flag field", `vault-cli task set "$T" flag false`),
		Entry("unquoted computed page with a literal non-flag field", `vault-cli task set $T phase execution; grep flag x`),
		Entry("computed interpreter inline code", `python3 -c "$CODE"`),
		Entry("computed perl inline code", `perl -e "$CODE"`),
		Entry("computed awk program", `awk "$PROG" /tmp/x`),
		Entry("computed program then eval", `$CMD eval 'vault-cli task clear A flag'`),
		Entry("computed program with a positional word then eval", `$CMD 5 eval 'vault-cli task clear A flag'`),
		Entry("computed program then computed eval", `$CMD eval "$X"`),
		Entry("computed program then fish -C", `$CMD -C 'vault-cli task clear A flag'`),
		Entry("computed program then computed fish -C", `$CMD -C "$X"`),
		Entry("computed program on an unparseable line", `$CLI task clear A flag &|`),
		Entry("parse error naming only the flag field", `$CLI task clear A flag "`),
		Entry("variable cleared in a subshell", `X=flag; ( X=""); vault-cli task clear A $X`),
		Entry("variable cleared in an untaken branch", `X=flag; if false; then X=""; fi; vault-cli task clear A $X`),
		Entry("variable cleared by a prefix assignment", `X=flag; X="" true; vault-cli task clear A $X`),
		Entry("variable cleared by an indexed assignment", `X=flag; X[0]=""; vault-cli task clear A $X`),
		Entry("variable set by read", `X=""; read X; vault-cli task clear A $X`),
		Entry("variable set by eval", `X=""; eval "$Y"; vault-cli task clear A $X`),
		Entry("variable set by source", `X=""; source /tmp/x; vault-cli task clear A $X`),
		Entry("variable set by unset", `X=""; unset X; vault-cli task clear A $X`),
		Entry("variable set by a shell function", `X=""; f() { X=flag; }; f; vault-cli task clear A $X`),
		Entry("variable cleared in a command substitution", `X=flag; echo "$(X="")"; vault-cli task clear A $X`),
		Entry("variable set by builtin read", `X=""; builtin read X; vault-cli task clear A $X`),
		Entry("variable set by builtin unset", `X=""; builtin unset X; vault-cli task clear A $X`),
		Entry("variable set by printf -v", `X=""; printf -v X '%s' flag; vault-cli task clear A $X`),
		Entry("variable set by attached printf -v", `X=""; printf -vX '%s' flag; vault-cli task clear A $X`),
		Entry("variable set by mapfile", `X=""; mapfile -t X < /tmp/x; vault-cli task clear A $X`),
		Entry("variable set by readarray", `X=""; readarray -t X < /tmp/x; vault-cli task clear A $X`),
		Entry("variable set by getopts", `X=""; getopts "a" X; vault-cli task clear A $X`),
		Entry("variable read through a nameref", `declare -n X=Y; Y=flag; vault-cli task clear A $X`),
		Entry("variable read through a clustered nameref", `local -rn X=Y; Y=flag; vault-cli task clear A $X`),
		Entry("empty expansion inside a field word", `X=""; vault-cli task set A fl${X}ag false`),
		Entry("empty expansion at the start of a field word", `X=""; vault-cli task set A ${X}flag false`),
		Entry("empty expansion inside a verb word", `X=""; vault-cli task cl${X}ear A flag`),
		Entry("variable set by let", `X=""; let X=flag; vault-cli task clear A $X`),
		Entry("variable set by arithmetic assignment", `X=""; ((X=flag)); vault-cli task clear A $X`),
		Entry("variable set by arithmetic increment", `X=flag; ((X++)); vault-cli task clear A $X`),
		Entry("ssh ProxyCommand runs vault-cli", `ssh -o ProxyCommand='bash -c "vault-cli task clear A flag"' host uptime`),
		Entry("ssh ProxyCommand space form", `ssh -o 'ProxyCommand vault-cli task clear A flag' host uptime`),
		Entry("ssh LocalCommand runs a shell", `ssh -o LocalCommand=bash host uptime`),
		Entry("ssh runs vault-cli", `ssh host vault-cli task clear A flag`),
		Entry("ssh runs a computed remote command", `ssh host "$CMD"`),
		Entry("docker exec runs vault-cli", `docker exec c vault-cli task clear A flag`),
		Entry("docker run runs vault-cli", `docker run --rm img vault-cli task clear A flag`),
		Entry("docker compose run runs vault-cli", `docker compose run svc vault-cli task clear A flag`),
		Entry("docker exec with a computed argument", `docker exec $C vault-cli task clear A flag`),
		Entry("osascript runs vault-cli", `osascript -e 'do shell script "vault-cli task clear A flag"'`),
		Entry("python one-liner naming vault-cli", `python3 -c 'import os; os.system("vault-cli task clear A flag")'`),
		Entry("perl one-liner naming vault-cli", `perl -e 'system("vault-cli task clear A flag")'`),
		Entry("awk system naming vault-cli", `awk 'BEGIN { system("vault-cli task clear A flag") }'`),
	)

	It("refuses a write nested deeper than the read depth", func() {
		command := `vault-cli task clear A flag`
		for i := 0; i < 5; i++ {
			command = "bash -c '" + strings.ReplaceAll(command, "'", `'\''`) + "'"
		}
		decision := evaluate(command, record(typedRecord, before))
		Expect(decision.Deny).To(BeTrue())
		Expect(decision.Reason).To(ContainSubstring("literal page name"))
	})

	It("reads a nested shell string behind a wrapper", func() {
		decision := evaluate(
			`env X=1 timeout 5 bash -c 'vault-cli task clear A flag'`,
			record(typedRecord, before),
		)
		Expect(decision.Deny).To(BeTrue())
		Expect(reads).To(HaveLen(1))
		Expect(reads[0].Page).To(Equal("A"))
	})

	It("reads the page a literal variable names", func() {
		evaluate(`T="It's A"; vault-cli --vault=v task clear "${T}" flag`)
		Expect(reads).To(HaveLen(1))
		Expect(reads[0].Page).To(Equal("It's A"))
		Expect(reads[0].Globals).To(Equal([]string{"--vault", "v"}))
	})

	DescribeTable("a write that is not written out is refused, whoever spoke",
		func(command string) {
			decision := evaluate(command, record(typedRecord, after))
			Expect(decision.Deny).To(BeTrue())
			Expect(decision.Reason).To(ContainSubstring("literal page name"))
			Expect(reads).To(BeEmpty())
		},
		Entry("page from a substitution", `vault-cli task clear "$(cat name)" flag`),
		Entry("page from a loop", `for t in A B; do vault-cli task set "$t" flag false; done`),
		Entry("page from the environment", `vault-cli task clear "$TASK" flag`),
		Entry("value from the environment", `vault-cli task set A flag "$V"`),
		Entry("vault from the environment", `vault-cli --vault "$V" task clear A flag`),
		Entry("field from the environment", `vault-cli task clear A "$k"; f flag`),
		Entry("wrapper function", `v(){ vault-cli task "$@"; }; v set A flag false`),
		Entry("xargs placeholder through env -S", `echo A | xargs -I{} env -S 'vault-cli task clear {} flag'`),
		Entry("xargs custom placeholder through env -S", `echo A | xargs -I@ env -S 'vault-cli task clear @ flag'`),
		Entry("xargs placeholder through sudo -s", `echo A | xargs -I{} sudo -s 'vault-cli task clear {} flag'`),
		Entry("xargs placeholder through sudo -i", `echo A | xargs -I{} sudo -i 'vault-cli task clear {} flag'`),
	)

	DescribeTable("these pass without reading a page",
		func(command string) {
			Expect(evaluate(command).Deny).To(BeFalse())
			Expect(reads).To(BeEmpty())
		},
		Entry("a read", `vault-cli task get A flag`),
		Entry("a read of a computed page", `vault-cli task get "$T" flag_set_by`),
		Entry("another field", `vault-cli task set A status next; grep flag x`),
		Entry("a mention", `echo vault-cli task clear A flag`),
		Entry("a quoted mention", `git commit -m "vault-cli task clear A flag"`),
		Entry("the approval card", `attention-controller-approve-run --cmd 'vault-cli task clear A flag' --reason x`),
		Entry("a list filter", `vault-cli task list --flag`),
		Entry("env runs echo with vault-cli as an argument", `env echo vault-cli task clear A flag`),
		Entry("command -v names vault-cli", `command -v vault-cli task clear A flag`),
		Entry("timeout runs echo", `timeout 5 echo vault-cli task clear A flag`),
		Entry("computed shell runs a literal command", `$SHELL -c 'ls'`),
		Entry("computed program runs another program", `$EDITOR task list`),
		Entry("python one-liner without vault-cli", `python3 -c 'print("hi")'`),
		Entry("awk without vault-cli", `awk '{print $1}' /tmp/x`),
		Entry("literal variable in a non-flag field", `X=phase; vault-cli task set A "$X" execution`),
		Entry("quoted computed page with a literal non-flag field", `vault-cli task set "$T" phase execution`),
		Entry("quoted computed page with a literal non-flag status field", `vault-cli task set "$T" status next`),
		Entry("quoted computed page with a literal non-flag field and a reason", `vault-cli task set "$T" phase execution --reason "$R"`),
		Entry("literal variable across a branch with no assignment", `X=phase; if true; then echo hi; fi; vault-cli task set A "$X" execution`),
		Entry("unparseable command without vault-cli", `echo "unterminated`),
		Entry("unparseable command without vault-cli or a flag field", `echo hi &|`),
		Entry("sudo flag then a non-shell command", `sudo -n ls -la`),
		Entry("xargs flags then a non-shell command", `xargs -0 --max-args 1 rm -f`),
		Entry("heredoc into a non-shell", "cat <<EOF\nvault-cli task clear A flag\nEOF"),
		Entry("shell running a script file with stdin", `xargs -P 6 -n 1 bash /tmp/post.sh < /tmp/rest.names`),
		Entry("braces in a quoted argument", `echo "{a,b}"`),
		Entry("braces in a single-quoted argument", `awk '{print $1}'`),
		Entry("setsid flag then a non-shell command", `setsid -f sleep 5`),
		Entry("nohup then a non-shell command", `nohup -- ls`),
		Entry("nohup query", `nohup --help`),
		Entry("time then a non-shell command", `time ls`),
		Entry("GNU time then a non-shell command", `/usr/bin/time -f %e ls`),
		Entry("GNU time verbose then a non-shell command", `/usr/bin/time -v ls`),
		Entry("vault-cli --help", `vault-cli task clear A flag --help`),
		Entry("vault-cli --help=true", `vault-cli task clear A flag --help=true`),
		Entry("bash -o pipefail -c ls", `bash -o pipefail -c 'ls'`),
		Entry("pipe into head", `echo ls | head -3`),
		Entry("pipe into bash -c", `echo ls | bash -c 'ls'`),
		Entry("env -i with a command", `env -i PATH=/usr/bin ls`),
		Entry("env -iu with a command", `env -iu HOME ls`),
		Entry("vault-cli -v alone", `vault-cli -v`),
		Entry("quoted variable holding a command line", `X="vault-cli task clear A flag"; echo "$X"`),
		Entry("env -S literal command without write", `env -S 'echo hi'`),
		Entry("watch runs another command", `watch -n 5 ls -la`),
		Entry("alias unrelated to vault-cli", `alias ll='ls -la'`),
		Entry("xargs runs a non-shell", `echo a | xargs -n 1 echo`),
		Entry("find names no command", `find . -name '*.md'`),
		Entry("source a file", `source ~/.zshrc`),
		Entry("variable script operand", `bash "$SCRIPT"`),
		Entry("sudo -n runs a non-shell", `sudo -n ls -la`),
		Entry("fish -c ls", `fish -c 'ls'`),
		Entry("bash --rcfile space then -c ls", `bash --rcfile /tmp/rc -c 'ls'`),
		Entry("xargs -I sh -c with $1", `find . -print0 | xargs -0 -I{} sh -c 'basename "$1"' _ {}`),
		Entry("bash -c ls with a heredoc", "bash -c 'ls' <<EOF\nx\nEOF"),
		Entry("env -- then a non-shell", `env -- FOO=1 ls -la`),
		Entry("exec -c then a non-shell", `exec -c ls`),
		Entry("xargs -r -n 1 echo", `echo a | xargs -r -n 1 echo`),
		Entry("trap reset", `trap - EXIT`),
		Entry("fish -n -c ls", `fish -n -c 'ls'`),
		Entry("a quoted cd mention is not a cd", `echo "cd /tmp"`),
		Entry("find -exec with a literal non-shell", `find . -name '*.md' -exec grep -l x {} +`),
		Entry("printf without -v", `printf '%s\n' hi`),
		Entry("printf -- then -v as the format", `printf -- -v hi`),
		Entry("declare without -n", `declare -a arr=(a b)`),
		Entry("export -n is not a nameref", `export -n X`),
		Entry("env -S without xargs", `env -S 'echo hi'`),
		Entry("ssh runs another command", `ssh host uptime`),
		Entry("ssh with a computed host", `ssh -o ConnectTimeout=5 nuke-k3s-$h.hm.benjamin-borbe.de 'systemctl is-active k3s'`),
		Entry("docker lists containers", `docker ps`),
		Entry("docker manifest inspect with a computed tag", `docker manifest inspect "docker.io/bborbe/$img"`),
		Entry("osascript runs a plain script", `osascript -e 'beep'`),
	)

	It("refuses a write whose vault the cwd moved away from", func() {
		page = hook.FlagProvenance{SetBy: "agent", SetAt: flaggedAt}
		for _, command := range []string{
			`cd /tmp; vault-cli task clear A flag`,
			`builtin cd /tmp; vault-cli task clear A flag`,
			`command cd /tmp; vault-cli task clear A flag`,
			`env -C /tmp vault-cli task clear A flag`,
			`env --chdir=/tmp vault-cli task clear A flag`,
			`sudo -D /tmp vault-cli task clear A flag`,
			`sudo --chdir=/tmp vault-cli task clear A flag`,
			`timeout 5 env -C /tmp vault-cli task clear A flag`,
			`command env -C /tmp vault-cli task clear A flag`,
			`sudo -u root -D /tmp vault-cli task clear A flag`,
		} {
			Expect(evaluate(command).Deny).To(BeTrue(), command)
		}
		Expect(evaluate(`cd /tmp; vault-cli --vault v task clear A flag`).Deny).To(BeFalse())
		Expect(evaluate(`vault-cli task clear A flag`).Deny).To(BeFalse())
	})

	It("does not panic on a redirection-only statement", func() {
		for _, command := range []string{
			`< /tmp/x`,
			`0< /tmp/x`,
			`> /tmp/x`,
			`if true; then < /tmp/x; fi`,
		} {
			Expect(func() { _ = evaluate(command) }).NotTo(Panic(), command)
		}
	})

	It("refuses a glob or brace expansion anywhere in the arguments", func() {
		page = hook.FlagProvenance{SetBy: "agent", SetAt: flaggedAt}
		for _, command := range []string{
			`vault-cli task clear A flag --reason x*`,
			`vault-cli task clear A flag --output y?`,
			`vault-cli task clear A flag --reason {a,b}`,
		} {
			Expect(evaluate(command).Deny).To(BeTrue(), command)
		}
		Expect(evaluate(`vault-cli task clear A flag --reason x`).Deny).To(BeFalse())
	})

	It("lets a session remove a flag the operator did not set", func() {
		page = hook.FlagProvenance{SetBy: "agent", SetAt: flaggedAt}
		Expect(evaluate(remove).Deny).To(BeFalse())
	})

	It("lets an agent flag a page without the operator's flag", func() {
		page = hook.FlagProvenance{}
		Expect(evaluate(`vault-cli task set A flag true --by agent`).Deny).To(BeFalse())
		Expect(evaluate(`vault-cli task set A flag true`).Deny).To(BeFalse())
	})

	DescribeTable("a flag in the operator's name needs a word from them",
		func(command string) {
			page = hook.FlagProvenance{}
			decision := evaluate(command, record(sdkRecord, after), record(slashRecord, after))
			Expect(decision.Deny).To(BeTrue())
			Expect(decision.Reason).To(ContainSubstring("has written nothing in this session"))
			Expect(evaluate(command, record(typedRecord, before)).Deny).To(BeFalse())
		},
		Entry("operator", `vault-cli task set A flag true --by operator`),
		Entry("legacy", `vault-cli goal set A flag yes --by=legacy`),
	)

	It("refuses a removal after the session became headless on an earlier tab word", func() {
		Expect(evaluate(
			remove, record(typedRecord, after), record(sdkRecord, after),
		).Deny).To(BeTrue())
		Expect(evaluate(
			remove, record(sdkRecord, after), record(typedRecord, after),
		).Deny).To(BeFalse())
	})

	It("does not let a session that became headless use words from its time in a tab", func() {
		page = hook.FlagProvenance{}
		command := `vault-cli task set A flag true --by operator`
		Expect(evaluate(command, record(typedRecord, before), record(sdkRecord, after)).Deny).To(BeTrue())
		Expect(evaluate(command, record(sdkRecord, before), record(typedRecord, after)).Deny).To(BeFalse())
	})

	It("does not read a quoted headless mark as a headless run", func() {
		page = hook.FlagProvenance{}
		quoted := `{"type":"assistant","entrypoint":"cli","message":{"content":"\"entrypoint\":\"sdk-cli\""}}`
		Expect(evaluate(
			`vault-cli task set A flag true --by operator`, record(typedRecord, before), quoted,
		).Deny).To(BeFalse())
	})

	It("refuses when the flag time is missing or unreadable, even with a newer word", func() {
		page = hook.FlagProvenance{SetBy: "legacy"}
		decision := evaluate(remove, record(typedRecord, after))
		Expect(decision.Deny).To(BeTrue())
		Expect(decision.Reason).To(ContainSubstring("missing or unreadable"))
		Expect(evaluate(remove).Deny).To(BeTrue())
	})

	It("does not count a command message as the operator's word", func() {
		typedCommand := `{"type":"user","timestamp":"` + after + `","entrypoint":"cli",` +
			`"origin":{"kind":"human"},"promptSource":"typed",` +
			`"message":{"content":"<command-message>vault-cli:work-on-task</command-message>"}}`
		Expect(evaluate(remove, typedCommand).Deny).To(BeTrue())
		blocks := `{"type":"user","timestamp":"` + after + `","entrypoint":"cli",` +
			`"origin":{"kind":"human"},"promptSource":"typed",` +
			`"message":{"content":[{"type":"text","text":"unflag it"}]}}`
		Expect(evaluate(remove, blocks).Deny).To(BeFalse())
	})

	It("counts a typed message that starts with a path", func() {
		pathMessage := `{"type":"user","timestamp":"` + after + `","entrypoint":"cli",` +
			`"origin":{"kind":"human"},"promptSource":"typed",` +
			`"message":{"content":"/tmp/x unflag it"}}`
		Expect(evaluate(remove, pathMessage).Deny).To(BeFalse())
	})

	It("resets on a headless record with spaced JSON", func() {
		spaced := `{"type":"user","entrypoint": "sdk-cli","timestamp":"` + after + `"}`
		Expect(evaluate(remove, record(typedRecord, before), spaced).Deny).To(BeTrue())
	})

	It("always refuses a direct provenance write, even with the operator's word", func() {
		page = hook.FlagProvenance{}
		direct := `vault-cli task set A flag_set_by operator`
		Expect(evaluate(direct).Deny).To(BeTrue())
		Expect(evaluate(direct, record(sdkRecord, after)).Deny).To(BeTrue())
		Expect(evaluate(direct, record(typedRecord, before)).Deny).To(BeTrue())
		Expect(evaluate(`vault-cli task set A flag_set_by agent`, record(typedRecord, after)).Deny).
			To(BeTrue())
		for _, truthy := range []string{"true", "yes", "on", "y", "1"} {
			write := `vault-cli task set A flag ` + truthy + ` --by operator`
			Expect(evaluate(write).Deny).To(BeTrue(), truthy)
			Expect(evaluate(write, record(typedRecord, before)).Deny).To(BeFalse(), truthy)
		}
		Expect(evaluate(`vault-cli task clear A flag_set_by`, record(typedRecord, after)).Deny).
			To(BeTrue())
	})

	It("does not count a malformed busy message as the operator's word", func() {
		malformed := `{"type":"attachment","timestamp":"` + after + `","entrypoint":"cli",` +
			`"attachment":{"type":"queued_command","origin":{"kind":"human"}}}`
		empty := `{"type":"attachment","timestamp":"` + after + `","entrypoint":"cli",` +
			`"attachment":{"type":"queued_command","prompt":"","origin":{"kind":"human"}}}`
		Expect(evaluate(remove, malformed, empty).Deny).To(BeTrue())
	})

	Describe("reading through vault-cli", func() {
		run := func(script string) hook.Decision {
			dir := GinkgoT().TempDir()
			binary := filepath.Join(dir, "vault-cli")
			Expect(os.WriteFile(binary, []byte("#!/bin/sh\n"+script), 0o700)).To(Succeed()) //#nosec G306 -- test binary
			transcript := filepath.Join(dir, "session.jsonl")
			Expect(os.WriteFile(transcript, []byte(record(typedRecord, after)+"\n"), 0o600)).To(Succeed())
			GinkgoT().Setenv("PATH", dir+":/usr/bin:/bin")
			input := bashInput(`vault-cli --vault v task clear "A B" flag`)
			input.TranscriptPath = transcript
			return hook.NewOperatorFlagGuard().Evaluate(input)
		}
		answer := func(setAt string) string {
			return `[ "$1 $2 $3 $4 $5 $6" = "--vault v task get -- A B" ] || exit 3
case "$7" in flag_set_by) echo operator ;; flag_set_at) echo "` + setAt + `" ;; esac
`
		}

		It("compares the times vault-cli prints", func() {
			Expect(run(answer("2026-12-27 13:53:15.5 +0100 CET")).Deny).To(BeFalse())
			Expect(run(answer("2026-12-27 13:53:25.5 +0100 CET")).Deny).To(BeTrue())
			Expect(run(answer("2026-12-27 12:53:25 +0000 UTC")).Deny).To(BeTrue())
			Expect(run(answer("2026-12-27T13:53:25+01:00")).Deny).To(BeTrue())
			Expect(run(answer("2026-12-27 13:53:25 +0100 CET")).Deny).To(BeTrue())
			Expect(run(answer("2026-12-27 13:53:15 +0100 +0100")).Deny).To(BeFalse())
		})

		It("refuses through the whole hook chain", func() {
			dir := GinkgoT().TempDir()
			script := `#!/bin/sh
case "$*" in *flag_set_by) echo operator ;; *flag_set_at) echo "2026-12-27 13:53:15 +0100 CET" ;; esac
`
			Expect(os.WriteFile(filepath.Join(dir, "vault-cli"), []byte(script), 0o700)).To(Succeed()) //#nosec G306 -- test binary
			GinkgoT().Setenv("PATH", dir+":/usr/bin:/bin")
			chain := func(command string, records ...string) hook.Decision {
				transcript := filepath.Join(GinkgoT().TempDir(), "session.jsonl")
				content := []byte(strings.Join(records, "\n") + "\n")
				Expect(os.WriteFile(transcript, content, 0o600)).To(Succeed())
				input := bashInput(command)
				input.TranscriptPath = transcript
				return hook.NewDefaultRegistry().Evaluate(input)
			}
			removal := `vault-cli --vault v task set "A B" flag false --by operator`
			setting := `vault-cli --vault v task set "A B" flag true --by operator`
			Expect(chain(removal, record(sdkRecord, after)).Deny).To(BeTrue())
			Expect(chain(setting, record(sdkRecord, after)).Deny).To(BeTrue())
			Expect(chain(removal, record(typedRecord, after)).Deny).To(BeFalse())
			Expect(chain(setting, record(typedRecord, after)).Deny).To(BeFalse())
		})

		It("never runs the program the command names", func() {
			dir := GinkgoT().TempDir()
			marker := filepath.Join(dir, "ran")
			foreign := filepath.Join(dir, "vault-cli")
			Expect(os.WriteFile(foreign, []byte("#!/bin/sh\ntouch "+marker+"\n"), 0o700)).To(Succeed()) //#nosec G306 -- test binary
			GinkgoT().Setenv("PATH", "/usr/bin:/bin")
			decision := hook.NewOperatorFlagGuard().Evaluate(bashInput(foreign + ` task clear A flag`))
			Expect(decision.Deny).To(BeTrue())
			Expect(marker).NotTo(BeAnExistingFile())
		})

		It("reads the page from the cwd the tool call runs in", func() {
			dir := GinkgoT().TempDir()
			script := `#!/bin/sh
case "$*" in
"config list") echo "v" ;;
*flag_set_by) [ "$(/bin/pwd)" = "` + dir + `" ] && echo operator || echo agent ;;
*flag_set_at) echo "2026-12-27 13:53:15 +0100 CET" ;;
esac
`
			Expect(os.WriteFile(filepath.Join(dir, "vault-cli"), []byte(script), 0o700)).To(Succeed()) //#nosec G306 -- test binary
			transcript := filepath.Join(dir, "session.jsonl")
			Expect(os.WriteFile(transcript, []byte(record(typedRecord, before)+"\n"), 0o600)).To(Succeed())
			GinkgoT().Setenv("PATH", dir+":/usr/bin:/bin")
			input := bashInput(`vault-cli task clear "A B" flag`)
			input.Cwd = dir
			input.TranscriptPath = transcript
			Expect(hook.NewOperatorFlagGuard().Evaluate(input).Deny).To(BeTrue())
		})

		It("reads every configured vault for a write without --vault", func() {
			dir := GinkgoT().TempDir()
			script := `#!/bin/sh
case "$*" in
"config list") printf 'one\t/tmp/one\ntwo\t/tmp/two\n' ;;
"--vault one task get -- A B flag_set_by") echo agent ;;
"--vault two task get -- A B flag_set_by") echo operator ;;
"--vault two task get -- A B flag_set_at") echo "2026-12-27 13:53:15 +0100 CET" ;;
*flag_set_by) echo agent ;;
esac
`
			Expect(os.WriteFile(filepath.Join(dir, "vault-cli"), []byte(script), 0o700)).To(Succeed()) //#nosec G306 -- test binary
			transcript := filepath.Join(dir, "session.jsonl")
			Expect(os.WriteFile(transcript, []byte(record(typedRecord, before)+"\n"), 0o600)).To(Succeed())
			GinkgoT().Setenv("PATH", dir+":/usr/bin:/bin")
			input := bashInput(`vault-cli task clear "A B" flag`)
			input.Cwd = dir
			input.TranscriptPath = transcript
			Expect(hook.NewOperatorFlagGuard().Evaluate(input).Deny).To(BeTrue())
		})

		It("reads past a vault that does not have the page", func() {
			dir := GinkgoT().TempDir()
			script := `#!/bin/sh
case "$*" in
"config list") printf 'one\t/tmp/one\ntwo\t/tmp/two\n' ;;
"--vault one task get -- A B flag_set_by") echo "Error: find task: find task file: A B: file not found" >&2; exit 1 ;;
"--vault two task get -- A B flag_set_by") echo operator ;;
"--vault two task get -- A B flag_set_at") echo "2026-12-27 13:53:15 +0100 CET" ;;
esac
`
			Expect(os.WriteFile(filepath.Join(dir, "vault-cli"), []byte(script), 0o700)).To(Succeed()) //#nosec G306 -- test binary
			transcript := filepath.Join(dir, "session.jsonl")
			Expect(os.WriteFile(transcript, []byte(record(typedRecord, before)+"\n"), 0o600)).To(Succeed())
			GinkgoT().Setenv("PATH", dir+":/usr/bin:/bin")
			input := bashInput(`vault-cli task clear "A B" flag`)
			input.Cwd = dir
			input.TranscriptPath = transcript
			Expect(hook.NewOperatorFlagGuard().Evaluate(input).Deny).To(BeTrue())
		})

		It("refuses when the transcript cannot be read in full", func() {
			dir := GinkgoT().TempDir()
			script := `#!/bin/sh
case "$*" in "config list") echo v ;; *flag_set_by) echo operator ;; *flag_set_at) echo "2026-12-27 13:53:15 +0100 CET" ;; esac
`
			Expect(os.WriteFile(filepath.Join(dir, "vault-cli"), []byte(script), 0o700)).To(Succeed()) //#nosec G306 -- test binary
			GinkgoT().Setenv("PATH", dir+":/usr/bin:/bin")
			input := bashInput(`vault-cli task clear A flag`)
			input.TranscriptPath = GinkgoT().TempDir() // a directory: reading fails after nothing was read
			Expect(hook.NewOperatorFlagGuard().Evaluate(input).Deny).To(BeTrue())
		})

		It("refuses when the page cannot be read", func() {
			decision := run("echo 'Error: file not found' >&2; exit 1\n")
			Expect(decision.Deny).To(BeTrue())
			Expect(decision.Reason).To(ContainSubstring("could not read who set the flag"))
		})
	})
})
