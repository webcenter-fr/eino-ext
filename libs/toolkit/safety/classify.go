package safety

import (
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/redact"
)

// CommandClass is the gate classification of one argv.
type CommandClass int

const (
	// CommandGated requires the dry-run/confirmed + ExecutionAuthorizer gate.
	// It is the ZERO VALUE: anything unclassified defaults to gated (fail
	// closed).
	CommandGated CommandClass = iota
	// CommandSafe is a provably read-only command: no gate required.
	CommandSafe
)

// String returns "safe" or "gated".
func (c CommandClass) String() string {
	if c == CommandSafe {
		return "safe"
	}
	return "gated"
}

// ClassifyCommand inspects argv and returns its class. Empty/blank argv[0] ->
// CommandGated.
//
// The classification is sound because both shell backends exec the argv
// directly, without a shell: ">", "|", ";", "&&" and backticks inside an
// argument are literal arguments, not operators (Kubernetes prefixes
// "/usr/bin/env --chdir=<dir> --"; Dagger uses WithExec). The only dangerous
// commands are therefore those that themselves write files, exec other
// programs, or open network connections. The regex blocklist stays applied on
// every execution as defense-in-depth — it is NOT the authorization boundary.
func ClassifyCommand(argv []string) CommandClass {
	if len(argv) == 0 {
		return CommandGated
	}
	name, ok := commandName(argv[0])
	if !ok {
		return CommandGated
	}
	rule, ok := safeCommands[name]
	if !ok {
		return CommandGated
	}
	if rule == nil || rule(argv[1:]) {
		return CommandSafe
	}
	return CommandGated
}

// ClassifyPipeline returns CommandGated if ANY argv in argvs is gated
// (worst-of). An empty pipeline is CommandSafe: there is nothing to execute.
func ClassifyPipeline(argvs [][]string) CommandClass {
	for _, argv := range argvs {
		if ClassifyCommand(argv) == CommandGated {
			return CommandGated
		}
	}
	return CommandSafe
}

// SafeCommandNames returns the sorted allowlisted executable names (for
// docs/tests). Argument-restricted entries are included: they are safe only for
// arguments their argRule accepts, which ClassifyCommand enforces.
func SafeCommandNames() []string {
	names := make([]string, 0, len(safeCommands))
	for name := range safeCommands {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// trustedBinDirs are the only absolute prefixes accepted for argv[0]. Any other
// path may point at a model-placed binary and is gated.
var trustedBinDirs = []string{"/bin/", "/usr/bin/", "/sbin/", "/usr/sbin/", "/usr/local/bin/"}

// commandName resolves argv[0] to a lowercase executable name. It returns
// ok == false (caller gates) when argv[0] is empty, is a path outside the
// well-known system directories (./ls, ../x, /workspace/x, ~/ls), or points
// below a subdirectory of one of them (/usr/bin/x/y).
func commandName(argv0 string) (string, bool) {
	if strings.TrimSpace(argv0) == "" {
		return "", false
	}
	if !strings.ContainsAny(argv0, `/\`) {
		return strings.ToLower(argv0), true
	}
	lower := strings.ToLower(argv0)
	for _, dir := range trustedBinDirs {
		if base, found := strings.CutPrefix(lower, dir); found {
			if base == "" || strings.ContainsAny(base, `/\`) {
				return "", false
			}
			return base, true
		}
	}
	return "", false
}

// argRule reports whether args are provably read-only for the command it is
// registered for. nil means "unconditionally safe".
type argRule func(args []string) bool

// safeCommands is the allowlist. Executables that are absent from it (and
// exec-wrappers, interpreters, file mutators, network tools and package
// managers in particular) default to CommandGated.
var safeCommands = map[string]argRule{
	// Unconditional pure readers and filters.
	"ls": nil, "dir": nil, "pwd": nil, "cat": nil,
	"zcat": nil, "bzcat": nil, "xzcat": nil, "gzcat": nil,
	"tac": nil, "head": nil, "tail": nil, "nl": nil,
	// less/more are safe because both backends run with TTY:false, so their
	// interactive shell-escape commands are inert (they cannot prompt). Their
	// argument rules still gate less's log-file copy (-o/-O/--log-file) and
	// every "+cmd" init command (a "+!command" shell escape would otherwise
	// execute without the gate).
	"less": lessArgsSafe, "more": moreArgsSafe,
	"file": nil, "stat": nil, "du": nil, "df": nil, "free": nil,
	"uptime": nil, "uname": nil, "whoami": nil, "id": nil, "groups": nil,
	"logname": nil, "arch": nil, "tty": nil,
	"wc": nil, "rev": nil, "expand": nil, "unexpand": nil, "fold": nil,
	"fmt": nil, "column": nil, "paste": nil, "join": nil, "comm": nil,
	// sort is read-only except for its -o/--output flag, which writes a file.
	"sort": sortArgsSafe,
	// uniq writes a file when given a second operand (INPUT OUTPUT).
	"uniq": uniqArgsSafe,
	"cut": nil, "tr": nil, "diff": nil, "cmp": nil,
	"md5sum": nil, "sha1sum": nil, "sha256sum": nil, "sha512sum": nil,
	// base64 is a pure filter in both directions: without a shell redirect it
	// cannot write files.
	"base64": nil, "hexdump": nil, "od": nil, "xxd": nil, "strings": nil,
	// tree lists directories; its -o/--file output options write a file.
	"tree": treeArgsSafe,
	"ps": nil, "pgrep": nil, "pidof": nil,
	// grep family: read-only matchers, no file output without a shell redirect.
	"grep": nil, "egrep": nil, "fgrep": nil,
	// jq is a pure filter. yq (mikefarah) can edit files in place (-i) and
	// write split outputs, so it keeps an argument rule.
	"jq": nil, "yq": yqArgsSafe,
	"echo": nil, "printf": nil, "yes": nil, "true": nil, "false": nil,
	"sleep": nil, "cal": nil, "ncal": nil,
	"which": nil, "whereis": nil, "type": nil,
	// hostname with no operand only prints; an operand or -F/--file sets the
	// hostname (mutation) and is gated.
	"hostname": hostnameArgsSafe,

	// Argument-restricted entries.
	"env":      envArgsSafe,
	"printenv": printenvArgsSafe,
	"find":     findArgsSafe,
	"sed":      sedArgsSafe,
	"tar":      tarArgsSafe,
	"rg":       rgArgsSafe,
	"top":      topArgsSafe,
	"git":      gitArgsSafe,
}

// envArgsSafe keeps only a bare "env" safe: any argument runs a command or sets
// a variable. Sidecar isolation (components/tool/shell) removes credentials
// from the sidecar environment, so bare "env" output is non-sensitive by
// construction.
func envArgsSafe(args []string) bool {
	return len(args) == 0
}

// printenvArgsSafe keeps "printenv" safe only when no requested variable name
// looks credential-bearing. The blocklist hard-blocks the worst names as a
// second layer.
func printenvArgsSafe(args []string) bool {
	for _, arg := range args {
		if redact.IsSensitiveKey(strings.TrimLeft(arg, "-")) {
			return false
		}
	}
	return true
}

// findWriteArgs delete, execute or write files.
var findWriteArgs = []string{
	"-delete", "-exec", "-execdir", "-ok", "-okdir",
	"-fprint", "-fprint0", "-fls", "-fprintf",
}

// findArgsSafe gates any find invocation that can delete, exec or write.
func findArgsSafe(args []string) bool {
	for _, arg := range args {
		if slices.Contains(findWriteArgs, arg) {
			return false
		}
	}
	return true
}

// sedSubstitutionFlags is the conservative allowlist of s-command flags that
// are provably read-only. It deliberately excludes GNU sed's "w file" (write
// the pattern space to a file) and "e" (execute the replacement as a shell
// command) flags: both would mutate files / execute a program while the
// command is classified safe.
var sedSubstitutionFlags = regexp.MustCompile(`^[0-9gGpPiImM]*$`)

// sedArgsSafe gates in-place edits, script files (-f, whose content is
// unknown) and every script segment that can write a file (w/W, including the
// "w file" and "s/a/b/w file" forms where the filename follows w with no
// space) or execute a command (GNU sed's e command and the s///e flag).
//
// The analysis is deliberately conservative: only substitutions and
// translations whose trailing flags pass sedSubstitutionFlags, plus a small
// read-only command set (p, P, d, D, n, N, g, G, h, H, x, =, z, l, F, q, b,
// t, T, :), are classified safe. Everything else — addresses with unknown
// commands, blocks, append/insert/change, w/W/e/r/R — is gated. Over-gating
// is acceptable (fail closed); under-gating is not.
func sedArgsSafe(args []string) bool {
	scripts := make([]string, 0, 2)
	scriptOpt := false // a script was provided through -e/--expression
	operandIdx := -1   // index of the first bare operand (the script, unless scriptOpt)
	endOfOpts := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case endOfOpts:
			// Operands after --: files (or the script if it is the first
			// operand and no -e/-f was seen).
			if operandIdx < 0 && !scriptOpt {
				operandIdx = i
			}
		case arg == "--":
			endOfOpts = true
		case arg == "-i" || strings.HasPrefix(arg, "-i"):
			return false // in-place edit (also -i.bak, -ni, …)
		case arg == "--in-place" || strings.HasPrefix(arg, "--in-place="):
			return false
		case strings.HasPrefix(arg, "--expression="):
			scripts = append(scripts, strings.TrimPrefix(arg, "--expression="))
			scriptOpt = true
		case arg == "--expression":
			i++
			if i >= len(args) {
				return false
			}
			scripts = append(scripts, args[i])
			scriptOpt = true
		case arg == "--file" || strings.HasPrefix(arg, "--file="):
			return false // script read from a file: content unknown
		case strings.HasPrefix(arg, "--"):
			// Other long options (--posix, --sandbox, --null-data, …) cannot
			// carry a script.
		case len(arg) > 1 && arg[0] == '-':
			// Short option cluster. -e (and -f) carry the script in the rest
			// of the cluster or in the next argument.
			rest := arg[1:]
			for j := 0; j < len(rest); j++ {
				switch rest[j] {
				case 'i':
					return false
				case 'f':
					return false // script read from a file: content unknown
				case 'e':
					if j+1 < len(rest) {
						scripts = append(scripts, rest[j+1:])
					} else {
						i++
						if i >= len(args) {
							return false
						}
						scripts = append(scripts, args[i])
					}
					scriptOpt = true
					j = len(rest) // cluster consumed by the script value
				}
			}
		default:
			// Bare operand: the script when it is the first one and no
			// -e/--expression was given, an input file otherwise.
			if operandIdx < 0 && !scriptOpt {
				operandIdx = i
			}
		}
	}
	if operandIdx >= 0 && !scriptOpt {
		scripts = append(scripts, args[operandIdx])
	}
	for _, script := range scripts {
		if !sedScriptSafe(script) {
			return false
		}
	}
	return true
}

// sedScriptSafe reports whether every ';'/newline-separated segment of the
// script is provably read-only.
func sedScriptSafe(script string) bool {
	if script == "" {
		return false
	}
	for _, segment := range strings.FieldsFunc(script, func(r rune) bool {
		return r == ';' || r == '\n'
	}) {
		if !sedSegmentSafe(strings.TrimSpace(segment)) {
			return false
		}
	}
	return true
}

// sedReadonlyCommands are single-letter sed commands that neither write files
// nor execute anything and take no argument.
const sedReadonlyCommands = "pPdDnNgGhHxz=lF"

// sedSegmentSafe analyzes one script segment (one command with its optional
// addresses).
func sedSegmentSafe(seg string) bool {
	if seg == "" {
		return false
	}
	if strings.HasPrefix(seg, "#") {
		return true // comment line
	}
	i := 0
	if !sedSkipAddress(seg, &i) {
		return false
	}
	if i < len(seg) && (seg[i] == ',' || seg[i] == ';') {
		i++
		if !sedSkipAddress(seg, &i) {
			return false
		}
	}
	if i < len(seg) && seg[i] == '!' {
		i++
	}
	if i >= len(seg) {
		return false // bare address with no command: not in the safe set
	}
	switch seg[i] {
	case 's':
		return sedSubstitutionSafe(seg, i)
	case 'y':
		return sedTranslationSafe(seg, i)
	case 'q', 'Q':
		return sedIsDigits(seg[i+1:])
	case 'b', 't', 'T', ':':
		rest := strings.TrimSpace(seg[i+1:])
		return rest == "" || sedIsLabel(rest)
	default:
		return len(seg)-i == 1 && strings.IndexByte(sedReadonlyCommands, seg[i]) >= 0
	}
}

// sedSkipAddress consumes one leading address (a line number, "$", /re/ or
// \cREc) starting at *i. It leaves *i untouched when there is no address.
func sedSkipAddress(seg string, i *int) bool {
	j := *i
	if j >= len(seg) {
		return false
	}
	switch c := seg[j]; {
	case c == '$':
		j++
	case c == '/':
		j++
		if !sedSkipToDelimiter(seg, &j, '/') {
			return false
		}
	case c == '\\':
		if j+1 >= len(seg) {
			return false
		}
		delim := seg[j+1]
		j += 2
		if !sedSkipToDelimiter(seg, &j, delim) {
			return false
		}
	case c >= '0' && c <= '9':
		for j < len(seg) && seg[j] >= '0' && seg[j] <= '9' {
			j++
		}
	}
	*i = j
	return true
}

// sedSkipToDelimiter advances *i past the next unescaped occurrence of delim.
func sedSkipToDelimiter(seg string, i *int, delim byte) bool {
	j := *i
	for j < len(seg) {
		switch seg[j] {
		case '\\':
			j += 2
		case delim:
			*i = j + 1
			return true
		default:
			j++
		}
	}
	return false
}

// isSedDelimiter rejects delimiters that cannot be told apart from command or
// separator characters (';' segments are split before this runs).
func isSedDelimiter(c byte) bool {
	switch {
	case c == 0, c == '\\', c == ';', c == '!', c == '$':
		return false
	case c >= '0' && c <= '9', c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		return false
	default:
		return true
	}
}

// sedSubstitutionSafe checks the "s" command starting at seg[i]: the flags
// after the third delimiter must pass sedSubstitutionFlags, which excludes
// the write (w) and execute (e) flags.
func sedSubstitutionSafe(seg string, i int) bool {
	if i+1 >= len(seg) || !isSedDelimiter(seg[i+1]) {
		return false
	}
	delim := seg[i+1]
	j := i + 2
	found := 0
	for j < len(seg) {
		switch seg[j] {
		case '\\':
			j += 2
		case delim:
			found++
			if found == 2 {
				return sedSubstitutionFlags.MatchString(seg[j+1:])
			}
			j++
		default:
			j++
		}
	}
	return false // malformed substitution (missing delimiters)
}

// sedTranslationSafe checks the "y" command: no flags are allowed after the
// third delimiter.
func sedTranslationSafe(seg string, i int) bool {
	if i+1 >= len(seg) || !isSedDelimiter(seg[i+1]) {
		return false
	}
	delim := seg[i+1]
	j := i + 2
	found := 0
	for j < len(seg) {
		switch seg[j] {
		case '\\':
			j += 2
		case delim:
			found++
			if found == 2 {
				return seg[j+1:] == ""
			}
			j++
		default:
			j++
		}
	}
	return false
}

// sedIsDigits reports whether s is empty or only digits.
func sedIsDigits(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

// sedIsLabel reports whether s is a sed label (letters, digits, underscores
// and dots; must not start with a digit).
func sedIsLabel(s string) bool {
	if s == "" || s[0] >= '0' && s[0] <= '9' {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '_' || c == '.' || c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' {
			continue
		}
		return false
	}
	return true
}

// sortArgsSafe gates sort's -o/--output flags, which write the result to a
// file instead of stdout.
func sortArgsSafe(args []string) bool {
	for _, arg := range args {
		switch {
		case arg == "--":
			return true // remaining operands are input files
		case arg == "-o" || strings.HasPrefix(arg, "-o"):
			return false
		case arg == "--output" || strings.HasPrefix(arg, "--output="):
			return false
		}
	}
	return true
}

// uniqArgsSafe gates a second operand: `uniq INPUT OUTPUT` writes OUTPUT.
// Option values (-f/-s/-w) are counted as operands too, which can only
// over-gate, never under-gate.
func uniqArgsSafe(args []string) bool {
	operands := 0
	for _, arg := range args {
		switch {
		case arg == "--":
			operands++ // "--" itself ends options; count remaining below
		case arg == "-":
			operands++ // stdin operand
		case strings.HasPrefix(arg, "-"):
			// option
		default:
			operands++
		}
		if operands >= 2 {
			return false
		}
	}
	return true
}

// lessArgsSafe gates less's log-file options (-o/-O/--log-file, which copy the
// input to a file) and every "+cmd" init command (less accepts "+!command"
// shell escapes as init commands).
func lessArgsSafe(args []string) bool {
	for _, arg := range args {
		switch {
		case arg == "--":
			return true // remaining operands are input files
		case arg == "-o" || arg == "-O", strings.HasPrefix(arg, "-o"), strings.HasPrefix(arg, "-O"):
			return false
		case strings.HasPrefix(arg, "--log-file"):
			return false
		case strings.HasPrefix(arg, "+"):
			return false
		}
	}
	return true
}

// moreArgsSafe gates more's "+cmd" init commands for symmetry with less.
func moreArgsSafe(args []string) bool {
	for _, arg := range args {
		switch {
		case arg == "--":
			return true
		case strings.HasPrefix(arg, "+"):
			return false
		}
	}
	return true
}

// treeArgsSafe gates tree's output-file options (-o, --file), which send the
// listing to a file instead of stdout.
func treeArgsSafe(args []string) bool {
	for _, arg := range args {
		switch {
		case arg == "--":
			return true // remaining operands are directories
		case arg == "-o" || strings.HasPrefix(arg, "-o"):
			return false
		case strings.HasPrefix(arg, "--file"):
			return false
		}
	}
	return true
}

// yqArgsSafe gates the mikefarah yq flags that write files: -i/--inplace
// (in-place edit) and --split-output (split output files).
func yqArgsSafe(args []string) bool {
	for _, arg := range args {
		switch {
		case arg == "--":
			return true
		case arg == "-i", arg == "--inplace", arg == "--in-place":
			return false
		case strings.HasPrefix(arg, "--inplace="), strings.HasPrefix(arg, "--in-place="):
			return false
		case strings.HasPrefix(arg, "--split-output"):
			return false
		}
	}
	return true
}

// hostnameArgsSafe keeps only flag-only hostname invocations safe: a bare
// operand (hostname NAME) or -F/--file sets the hostname, and is gated.
func hostnameArgsSafe(args []string) bool {
	for _, arg := range args {
		switch {
		case arg == "--":
			return false // operands after -- would set the hostname
		case arg == "-F" || strings.HasPrefix(arg, "-F"), arg == "--file", strings.HasPrefix(arg, "--file="):
			return false
		case !strings.HasPrefix(arg, "-"):
			return false
		}
	}
	return true
}

// tarSafeLongFlags are tar modes that only read (or write to stdout).
var tarSafeLongFlags = []string{"--list", "--create"}

// tarUnsafeLongFlags are tar modes and helpers that extract, append, update,
// delete, execute or otherwise mutate.
var tarUnsafeLongFlags = []string{
	"--extract", "--append", "--update", "--get", "--delete",
	"--remove-files", "--to-command", "--checkpoint-action",
	"--use-compress-program", "--rmt-command", "--rsh-command",
}

// tarArgsSafe keeps only list/create-to-stdout tar invocations safe. Creating
// an archive is safe only when the -f target is "-" (stdout): a real filename
// would write a file. --checkpoint-action, --use-compress-program and
// --rmt/--rsh-command execute programs and are always gated.
func tarArgsSafe(args []string) bool {
	safeMode := false
	createMode := false
	target := "-" // default archive is stdout
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--" || len(arg) < 2 {
			continue
		}
		if strings.HasPrefix(arg, "--") {
			name, value, hasValue := strings.Cut(arg, "=")
			if slices.Contains(tarUnsafeLongFlags, name) {
				return false
			}
			if slices.Contains(tarSafeLongFlags, name) {
				safeMode = true
				if name == "--create" {
					createMode = true
				}
			}
			if name == "--file" {
				if hasValue {
					target = value
				} else {
					i++
					if i >= len(args) {
						return false
					}
					target = args[i]
				}
			}
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			continue // file operand
		}
		for j := 1; j < len(arg); j++ {
			switch arg[j] {
			case 'x', 'r', 'u', 'I':
				return false
			case 'c':
				safeMode = true
				createMode = true
			case 't':
				safeMode = true
			case 'f':
				if rest := arg[j+1:]; rest != "" {
					target = rest
				} else {
					i++
					if i >= len(args) {
						return false
					}
					target = args[i]
				}
				j = len(arg) // the rest of the cluster is the -f value
			}
		}
	}
	if !safeMode {
		return false // no list/create mode flag: gated
	}
	if createMode && target != "-" {
		return false // create must write to stdout
	}
	return true
}

// rgArgsSafe gates ripgrep's --pre/--pre-glob preprocessor, which execs a
// command for every searched file.
func rgArgsSafe(args []string) bool {
	for _, arg := range args {
		switch {
		case arg == "--pre", arg == "--pre-glob":
			return false
		case strings.HasPrefix(arg, "--pre="), strings.HasPrefix(arg, "--pre-glob="):
			return false
		}
	}
	return true
}

// topArgsSafe keeps only batch mode with a bounded iteration count safe.
func topArgsSafe(args []string) bool {
	batch, iterations := false, false
	for _, arg := range args {
		switch {
		case arg == "-b", arg == "--batch-mode":
			batch = true
		case arg == "--iterations", strings.HasPrefix(arg, "--iterations="), strings.HasPrefix(arg, "-n"):
			iterations = true
		}
	}
	return batch && iterations
}

// safeGitSubcommands are read-only git subcommands that never write the object
// database, the index, the working tree or the configuration.
var safeGitSubcommands = []string{
	"status", "diff", "log", "show", "ls-files", "blame", "rev-parse",
	"describe", "shortlog", "grep", "cat-file", "rev-list", "count-objects",
	"name-rev", "merge-base", "verify-tag", "whatchanged",
}

// mutatingGitBranchArgs make "git branch" mutate a ref or the configuration.
var mutatingGitBranchArgs = []string{
	"-d", "-D", "-m", "-M", "-c", "-C", "--delete", "--move", "--copy",
	"-f", "--force", "-u", "--set-upstream-to", "--edit-description",
}

// mutatingGitTagArgs make "git tag" mutate a tag.
var mutatingGitTagArgs = []string{"-d", "-D", "--delete", "-f", "--force"}

// gitArgsSafe allows only read-only git subcommands. Note that "fetch" writes
// into .git and is therefore gated, like every subcommand not listed here.
func gitArgsSafe(args []string) bool {
	if len(args) == 0 {
		return false
	}
	subcommand, rest := args[0], args[1:]
	if slices.Contains(safeGitSubcommands, subcommand) {
		if subcommand == "grep" {
			// git grep -O/--open-files-in-pager executes the named pager.
			for _, arg := range rest {
				switch {
				case arg == "--":
					return true // remaining operands are paths
				case arg == "-O", strings.HasPrefix(arg, "-O"),
					arg == "--open-files-in-pager", strings.HasPrefix(arg, "--open-files-in-pager="):
					return false
				}
			}
		}
		return true
	}
	switch subcommand {
	case "remote":
		return len(rest) == 1 && (rest[0] == "-v" || rest[0] == "--verbose")
	case "branch":
		return gitListOnlySafe(rest, mutatingGitBranchArgs)
	case "tag":
		return gitListOnlySafe(rest, mutatingGitTagArgs)
	case "config":
		return len(rest) >= 1 && strings.HasPrefix(rest[0], "--get")
	}
	return false
}

// gitListOnlySafe reports whether args form a read-only ref listing: option
// arguments only, plus optional patterns after --list/-l. A bare name creates
// or mutates a ref (git branch NAME, git tag NAME) and is gated.
func gitListOnlySafe(args, mutatingArgs []string) bool {
	inList := false
	for _, arg := range args {
		switch {
		case inList && !strings.HasPrefix(arg, "--"):
			continue // pattern argument of --list/-l
		case arg == "--":
			return false // operands after -- are ref names
		case !strings.HasPrefix(arg, "-"):
			return false // bare name: creates or mutates a ref
		case slices.Contains(mutatingArgs, arg) || strings.HasPrefix(arg, "--set-upstream-to="):
			return false
		case arg == "--list" || arg == "-l":
			inList = true
		}
	}
	return true
}

// containsAny reports whether args contains any of the given values.
