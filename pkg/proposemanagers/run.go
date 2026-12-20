// Copyright (c) 2026 Benjamin Borbe All rights reserved.
// Use of this source code is governed by a BSD-style
// license that can be found in the LICENSE file.

package proposemanagers

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/bborbe/claude-supervisor/pkg"
)

const usageLine = "usage: propose-managers [-h] [--tasks-dir TASKS_DIR] [--post] [--compare] " +
	"[--clear] [--goal GOAL] [--json] [--threshold THRESHOLD] [--state-dir STATE_DIR] [--now NOW]\n"

const helpText = usageLine + "\n" +
	"Propose a manager for a goal that holds approved work and no live manager.\n" +
	"\n" +
	"options:\n" +
	"  -h, --help            show this help message and exit\n" +
	"  --tasks-dir TASKS_DIR scan this tasks dir instead of every configured vault's\n" +
	"  --post                post the cards; without it the run is a dry print\n" +
	"  --compare             print the declined-ask verdict per candidate and post nothing\n" +
	"  --clear               remove the declined-ask state for --goal\n" +
	"  --goal GOAL           the goal whose state --clear removes\n" +
	"  --json                emit the payload as JSON instead of the printed lines\n" +
	"  --threshold THRESHOLD approved-task count a goal must reach (default 2)\n" +
	"  --state-dir STATE_DIR override the declined-ask state directory\n" +
	"  --now NOW             ISO-8601 timestamp override for the snapshot\n"

// parsedArgs is the argparse surface.
type parsedArgs struct {
	tasksDirs []string
	post      bool
	compare   bool
	clear     bool
	goal      string
	hasGoal   bool
	jsonOut   bool
	threshold int
	stateDir  string
	now       string
	help      bool
	err       string
	extra     []string
}

// valueFlags are the options that take an argument.
var valueFlags = map[string]bool{
	"--tasks-dir": true, "--goal": true, "--threshold": true,
	"--state-dir": true, "--now": true,
}

// boolFlags are the store_true options.
var boolFlags = map[string]bool{
	"--post": true, "--compare": true, "--clear": true, "--json": true,
}

// parseArgs mirrors argparse for this parser's flag set.
func parseArgs(argv []string) parsedArgs {
	parsed := parsedArgs{threshold: Threshold}
	for index := 0; index < len(argv); index++ {
		argument := argv[index]
		if argument == "--" {
			parsed.extra = append(parsed.extra, argv[index+1:]...)
			return parsed
		}
		if argument == "-h" || argument == "--help" {
			parsed.help = true
			return parsed
		}
		if !strings.HasPrefix(argument, "--") {
			parsed.extra = append(parsed.extra, argument)
			continue
		}
		name, value, hasValue := strings.Cut(argument, "=")
		if boolFlags[name] {
			if hasValue {
				parsed.err = fmt.Sprintf("argument %s: ignored explicit argument %s", name, pyRepr(value))
				return parsed
			}
			switch name {
			case "--post":
				parsed.post = true
			case "--compare":
				parsed.compare = true
			case "--clear":
				parsed.clear = true
			case "--json":
				parsed.jsonOut = true
			}
			continue
		}
		if !valueFlags[name] {
			parsed.extra = append(parsed.extra, argument)
			continue
		}
		if !hasValue {
			if index+1 >= len(argv) {
				parsed.err = fmt.Sprintf("argument %s: expected one argument", name)
				return parsed
			}
			index++
			value = argv[index]
		}
		switch name {
		case "--tasks-dir":
			parsed.tasksDirs = append(parsed.tasksDirs, value)
		case "--goal":
			parsed.goal, parsed.hasGoal = value, true
		case "--threshold":
			parsedThreshold, err := strconv.Atoi(value)
			if err != nil {
				parsed.err = fmt.Sprintf("argument --threshold: invalid int value: %s", pyRepr(value))
				return parsed
			}
			parsed.threshold = parsedThreshold
		case "--state-dir":
			parsed.stateDir = value
		case "--now":
			parsed.now = value
		}
	}
	return parsed
}

// Run is `propose-managers [flags]`.
func Run(ctx context.Context, argv []string, out, errOut io.Writer) int {
	parsed := parseArgs(argv)
	if parsed.help {
		fmt.Fprint(out, helpText)
		return 0
	}
	if parsed.err != "" {
		fmt.Fprint(errOut, usageLine)
		fmt.Fprintf(errOut, "propose-managers: error: %s\n", parsed.err)
		return 2
	}
	if len(parsed.extra) > 0 {
		fmt.Fprint(errOut, usageLine)
		fmt.Fprintf(errOut, "propose-managers: error: unrecognized arguments: %s\n",
			strings.Join(parsed.extra, " "))
		return 2
	}
	env := resolveEnvironment()
	if parsed.stateDir != "" {
		env.stateDir = parsed.stateDir
		env.legacyStateDir = ""
	}
	client := pkg.VaultAPIClientFromEnv(proposemanagersVaultAPIURL())
	r := &runner{
		ctx: ctx, env: env, out: out, errOut: errOut, now: parsed.now,
		rows:   client,
		lister: pkg.NewVaultAPILister(client),
	}
	return r.run(parsed)
}

// run is the command body with the parsed arguments.
func (r *runner) run(parsed parsedArgs) int {
	if parsed.clear {
		return r.runClear(parsed)
	}
	if parsed.post && parsed.jsonOut {
		fmt.Fprintln(r.errOut, "UNKNOWN — --json implies a dry run and cannot be combined with --post")
		return 2
	}
	if parsed.post && parsed.compare {
		fmt.Fprintln(r.errOut, "UNKNOWN — --compare posts nothing and cannot be combined with --post")
		return 2
	}
	gathered, ok := r.gather(parsed)
	if !ok {
		return 2
	}
	if parsed.compare {
		return r.runCompare(gathered.cards)
	}
	if parsed.jsonOut {
		return r.runJSON(gathered.candidates, gathered.cards, gathered.resolved,
			gathered.count, gathered.free)
	}
	return r.runText(gathered.candidates, gathered.cards, gathered.resolved,
		gathered.count, gathered.free, parsed)
}

// runClear removes the declined-ask state for --goal.
func (r *runner) runClear(parsed parsedArgs) int {
	if !parsed.hasGoal || parsed.goal == "" {
		fmt.Fprintln(r.errOut, "UNKNOWN — --clear needs --goal")
		return 2
	}
	if r.clearState(parsed.goal) {
		fmt.Fprintf(r.out, "cleared %s\n", parsed.goal)
	} else {
		fmt.Fprintf(r.out, "no state for %s\n", parsed.goal)
	}
	return 0
}

// gathered is the command's computed state after the reads and the ranking.
type gathered struct {
	candidates []candidate
	cards      []candidate
	resolved   *capFacts
	count      int
	free       *int
}

// gather reads the roots, cap, board and topics, then qualifies and caps the cards.
// ok=false means a refusal was already printed.
func (r *runner) gather(parsed parsedArgs) (*gathered, bool) {
	roots := []root{}
	if len(parsed.tasksDirs) > 0 {
		roots = r.rootsFromArgs(parsed.tasksDirs)
	} else {
		roots = r.vaults()
	}
	if roots == nil {
		return nil, false
	}
	if len(roots) == 0 {
		fmt.Fprintln(r.errOut, "UNKNOWN — no vault declares a tasks_dir")
		return nil, false
	}
	roots, ok := r.resolveRootVaults(roots)
	if !ok {
		return nil, false
	}
	resolved := r.resolveCap()
	if resolved == nil {
		return nil, false
	}
	labels, registrations, ok := r.liveManagers()
	if !ok {
		fmt.Fprintln(r.errOut, "UNKNOWN — the live-manager count could not be taken (fleet-board.py --json)")
		return nil, false
	}
	count := len(labels)
	var free *int
	if resolved.hardInt != nil {
		value := *resolved.hardInt - count
		if value < 0 {
			value = 0
		}
		free = &value
	}
	topics := map[string]map[string]bool{}
	for _, vault := range roots {
		for goal, names := range topicsByGoal(vault) {
			if topics[goal] == nil {
				topics[goal] = map[string]bool{}
			}
			for name := range names {
				topics[goal][name] = true
			}
		}
	}
	vaultRows, rowsErr := ReadVaultRows(r.ctx, r.rows, roots)
	if rowsErr != nil {
		fmt.Fprintf(r.errOut, "UNKNOWN — the vault-api rows could not be read: %s\n", rowsErr)
		return nil, false
	}
	liveOK := func(subject, branch string) bool { return r.livenessOK(subject, branch) }
	candidates := qualify(scan(roots, vaultRows), vaultRows, labels, topics, parsed.threshold, registrations, liveOK)
	if !r.reportCollisions(candidates) {
		return nil, false
	}
	return &gathered{
		candidates: candidates,
		cards:      capCards(candidates, free),
		resolved:   resolved,
		count:      count,
		free:       free,
	}, true
}

// proposemanagersVaultAPIURL is the vault-api root the row reads target:
// VAULT_API_URL when set, else the local default.
func proposemanagersVaultAPIURL() string {
	if value := strings.TrimSpace(os.Getenv("VAULT_API_URL")); value != "" {
		return value
	}
	return pkg.DefaultVaultAPIURL
}

// resolveRootVaults maps each root to its configured vault-api vault name by
// path. The row read is keyed by vault name and a `--tasks-dir` root carries
// only a directory basename, so the vault list is the join; a tasks dir outside
// every configured vault is refused rather than read under a guessed name.
func (r *runner) resolveRootVaults(roots []root) ([]root, bool) {
	if r.lister == nil {
		fmt.Fprintln(r.errOut, "UNKNOWN — no vault lister is wired to resolve the vault names")
		return nil, false
	}
	out := make([]root, 0, len(roots))
	for _, item := range roots {
		vault, err := pkg.VaultForPath(r.ctx, r.lister, item.TasksDir)
		if err != nil {
			fmt.Fprintf(r.errOut, "UNKNOWN — %s is not inside a configured vault: %s\n", item.TasksDir, err)
			return nil, false
		}
		item.Name = vault.Name
		item.VaultPath = vault.Path
		out = append(out, item)
	}
	return out, true
}

// reportCollisions prints any shared dedup key and reports whether there were none.
func (r *runner) reportCollisions(candidates []candidate) bool {
	collisions := keyCollisions(candidates)
	if len(collisions) == 0 {
		return true
	}
	keys := make([]string, 0, len(collisions))
	for key := range collisions {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	for _, key := range keys {
		goals := append([]string{}, collisions[key]...)
		sort.Strings(goals)
		fmt.Fprintf(r.errOut,
			"UNKNOWN — dedup key %s is shared by %d goals (%s); the key carries no vault, "+
				"so one card would be silently swallowed\n",
			key, len(goals), strings.Join(goals, ", "))
	}
	return false
}

// pyStr renders a raw JSON value the way Python's f-string `str()` does.
func pyStr(value any) string {
	switch typed := value.(type) {
	case nil:
		return "None"
	case string:
		return typed
	case bool:
		if typed {
			return "True"
		}
		return "False"
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'g', -1, 64)
	}
	return fmt.Sprintf("%v", value)
}

// pyAny converts a raw decoded value into the ordered JSON tree.
func pyAny(value any) any {
	switch typed := value.(type) {
	case nil, string, bool:
		return typed
	case float64:
		if typed == float64(int64(typed)) {
			return int64(typed)
		}
		return typed
	case []any:
		out := pyArr{}
		for _, entry := range typed {
			out = append(out, pyAny(entry))
		}
		return out
	case map[string]any:
		keys := make([]string, 0, len(typed))
		for key := range typed {
			keys = append(keys, key)
		}
		sort.Strings(keys)
		out := pyObj{}
		for _, key := range keys {
			out = append(out, pyPair{Key: key, Val: pyAny(typed[key])})
		}
		return out
	}
	return nil
}

// runJSON emits the payload as JSON and returns 0 when cards exist, 3 otherwise.
func (r *runner) runJSON(
	candidates []candidate,
	cards []candidate,
	resolved *capFacts,
	count int,
	free *int,
) int {
	capObj := pyObj{
		{Key: "soft", Val: pyAny(resolved.soft)},
		{Key: "hard", Val: pyAny(resolved.hard)},
		{Key: "source", Val: pyAny(resolved.source)},
		{Key: "hardSource", Val: pyAny(resolved.hardSource)},
	}
	qualifying := pyArr{}
	for _, item := range candidates {
		qualifying = append(qualifying, candidatePy(item))
	}
	cardList := pyArr{}
	compareList := pyArr{}
	for _, item := range cards {
		built := cardFor(item, free, resolved.hardInt)
		cardList = append(cardList, cardPy(built))
		result := r.compare(item)
		compareList = append(compareList, pyObj{
			{Key: "verdict", Val: result.token},
			{Key: "reason", Val: result.reason},
			{Key: "item_id", Val: pyAny(result.itemID)},
		})
	}
	var freeValue any
	if free != nil {
		freeValue = *free
	}
	doc := pyObj{
		{Key: "cap", Val: capObj},
		{Key: "liveManagers", Val: count},
		{Key: "free", Val: freeValue},
		{Key: "qualifying", Val: qualifying},
		{Key: "cards", Val: cardList},
		{Key: "compare", Val: compareList},
	}
	fmt.Fprintln(r.out, encodePy(doc, 0))
	if len(cards) > 0 {
		return 0
	}
	return 3
}

// candidatePy renders one candidate in Python dict field order.
func candidatePy(item candidate) pyObj {
	tasks := pyArr{}
	for _, task := range item.Tasks {
		tasks = append(tasks, task)
	}
	rows := pyArr{}
	for _, title := range item.Rows {
		rows = append(rows, title)
	}
	startability := pyObj{}
	for _, title := range item.StartabilityKeys {
		startability = append(startability, pyPair{Key: title, Val: item.Startability[title]})
	}
	var priority any
	if item.Priority != nil {
		priority = *item.Priority
	}
	var phase any
	if item.Phase != nil {
		phase = *item.Phase
	}
	return pyObj{
		{Key: "goal", Val: item.Goal},
		{Key: "vault", Val: item.Vault},
		{Key: "approved", Val: item.Approved},
		{Key: "tasks", Val: tasks},
		{Key: "rows", Val: rows},
		{Key: "startability", Val: startability},
		{Key: "priority", Val: priority},
		{Key: "phase", Val: phase},
	}
}

// cardPy renders one card in Python dict field order.
func cardPy(built card) pyObj {
	options := pyArr{}
	for _, option := range built.Options {
		options = append(options, option)
	}
	return pyObj{
		{Key: "dedup_key", Val: built.DedupKey},
		{Key: "payload", Val: built.Payload},
		{Key: "context", Val: built.Context},
		{Key: "options", Val: options},
		{Key: "recommend", Val: built.Recommend},
	}
}

// runText emits the printed lines and returns the exit code.
func (r *runner) runText(
	candidates []candidate,
	cards []candidate,
	resolved *capFacts,
	count int,
	free *int,
	parsed parsedArgs,
) int {
	fmt.Fprintf(r.out, "managers: %d live / %s hard cap (soft %s, source: %s)\n",
		count, limitText(resolved.hardInt), limitText(resolved.softInt), pyStr(resolved.hardSource))
	fmt.Fprintf(r.out, "qualifying goals: %d · free slots: %s\n", len(candidates), limitText(free))
	if len(cards) == 0 {
		reason := "no free slot"
		if len(candidates) > 0 && free != nil && *free == 0 {
			reason = "at the manager cap"
		} else if len(candidates) == 0 {
			reason = "no qualifying goal"
		}
		fmt.Fprintf(r.out, "no card — %s\n", reason)
		return 3
	}
	for _, item := range cards {
		fmt.Fprintf(r.out, "  card: %s — %s (%s, %d approved)\n",
			cardKey(item), item.Goal, item.Vault, item.Approved)
	}
	if !parsed.post {
		fmt.Fprintln(r.out, "(dry run — pass --post to put these on the board)")
		return 0
	}
	return r.runPost(cards, free, resolved.hardInt, parsed.now)
}
