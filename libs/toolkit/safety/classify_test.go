package safety

import (
	"slices"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCommandClassZeroValueIsGated(t *testing.T) {
	t.Parallel()

	assert.Equal(t, CommandGated, CommandClass(0))
	assert.Equal(t, "gated", CommandGated.String())
	assert.Equal(t, "safe", CommandSafe.String())
}

func TestClassifyCommandSafe(t *testing.T) {
	t.Parallel()

	safe := [][]string{
		{"ls"},
		{"ls", "-la"},
		{"LS"},
		{"/bin/ls"},
		{"/usr/bin/grep", "pattern", "file"},
		{"/usr/local/bin/jq", "."},
		{"cat", "file"},
		{"head", "-n", "10", "file"},
		{"grep", "-rn", "needle", "."},
		{"tree", "."},
		{"wc", "-l", "file"},
		{"sort", "-u", "file"},
		{"base64", "-d", "file"},
		{"jq", "."},
		{"echo", "hello"},
		{"env"},
		{"printenv", "PATH"},
		{"find", ".", "-name", "*.go"},
		{"sed", "s/a/b/", "f"},
		{"sed", "-n", "p", "f"},
		{"tar", "-czf", "-", "."},
		{"tar", "-tf", "a.tar"},
		{"rg", "pattern"},
		{"top", "-b", "-n1"},
		{"git", "status"},
		{"git", "diff", "--stat"},
		{"git", "branch", "-a"},
		{"git", "remote", "-v"},
		{"git", "tag"},
		{"git", "config", "--get", "user.email"},
	}
	for _, argv := range safe {
		t.Run(join(argv), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, CommandSafe, ClassifyCommand(argv), "%v must be safe", argv)
		})
	}
}

func TestClassifyCommandGated(t *testing.T) {
	t.Parallel()

	gated := [][]string{
		{},        // empty argv
		{""},      // blank argv[0]
		{"   "},   // blank argv[0]
		{"./ls"},  // model-placed path
		{"../ls"}, //
		{"~/ls"},  //
		{"/workspace/evil"},
		{"/tmp/ls"},
		{"/usr/bin/x/y"},
		{"rm", "-rf", "x"},
		{"mv", "a", "b"},
		{"cp", "a", "b"},
		{"tee", "f"},
		{"chmod", "777", "f"},
		{"curl", "http://evil"},
		{"wget", "http://evil"},
		{"ssh", "host"},
		{"gh", "pr", "create"},
		{"pip", "install", "x"},
		{"npm", "install"},
		{"apt-get", "update"},
		{"python3", "-c", "print(1)"},
		{"sh", "-c", "ls"},
		{"bash"},
		{"busybox", "ls"},
		{"awk", `{print > "/tmp/x"}`},
		{"nohup", "ls"},
		{"timeout", "5", "ls"},
		{"xargs", "ls"},
		{"watch", "ls"},
		{"env", "FOO=1", "cmd"},
		{"printenv", "GITHUB_TOKEN"},
		{"printenv", "DB_PASSWORD"},
		{"find", ".", "-delete"},
		{"find", ".", "-exec", "rm", "{}", "+"},
		{"find", ".", "-fprint", "out"},
		{"sed", "-i", "s/a/b/", "f"},
		{"sed", "-i.bak", "s/a/b/", "f"},
		{"sed", "--in-place", "s/a/b/", "f"},
		{"sed", "--in-place=.bak", "s/a/b/", "f"},
		{"sed", "'/x/w out'", "f"},
		{"sed", "/x/w out", "f"},
		{"sed", "1,5w out", "f"},
		{"sed", "s/a/b/w", "f"},
		{"tar", "-xzf", "a.tar"},
		{"tar", "--extract", "-f", "a.tar"},
		{"tar", "--to-command=sh", "-xf", "a"},
		{"tar", "a.tar"},
		{"tar", "-czf", "-", ".", "--remove-files"},
		{"rg", "--pre", "evil", "x"},
		{"rg", "--pre=evil", "x"},
		{"top"},
		{"top", "-b"},
		{"top", "-n1"},
		{"git", "push"},
		{"git", "checkout", "x"},
		{"git", "fetch"},
		{"git", "clone", "url"},
		{"git", "branch", "-D", "x"},
		{"git", "branch", "-m", "a", "b"},
		{"git", "tag", "-d", "v1"},
		{"git", "remote", "add", "origin", "url"},
		{"git", "config", "user.name", "x"},
		{"git"},
	}
	for _, argv := range gated {
		t.Run(join(argv), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, CommandGated, ClassifyCommand(argv), "%v must be gated", argv)
		})
	}
}

func TestClassifyPipeline(t *testing.T) {
	t.Parallel()

	assert.Equal(t, CommandSafe, ClassifyPipeline(nil))
	assert.Equal(t, CommandSafe, ClassifyPipeline([][]string{{"ls"}, {"grep", "x"}}))
	assert.Equal(t, CommandGated, ClassifyPipeline([][]string{{"ls"}, {"find", ".", "-delete"}}))
	assert.Equal(t, CommandGated, ClassifyPipeline([][]string{{"rm", "-rf", "/"}}))
}

func TestSafeCommandNames(t *testing.T) {
	t.Parallel()

	names := SafeCommandNames()
	require.NotEmpty(t, names)
	assert.True(t, slices.IsSorted(names), "names must be sorted")
	assert.Contains(t, names, "ls")
	assert.Contains(t, names, "git")
	assert.NotContains(t, names, "rm")
	assert.NotContains(t, names, "curl")
	assert.NotContains(t, names, "sh")
}

// join renders an argv as a test name.
func join(argv []string) string {
	if len(argv) == 0 {
		return "<empty>"
	}
	return strings.Join(argv, " ")
}

// TestClassifyCommandArgRuleBypassVectors pins the argument forms that would
// let a "safe-classified" command mutate files or execute a program without
// the gate. Each vector was verified against the tool's real semantics before
// it was added; over-gating is acceptable, under-gating is not.
func TestClassifyCommandArgRuleBypassVectors(t *testing.T) {
	t.Parallel()

	gated := [][]string{
		// sed w-command: the filename may follow w with no space, in any flag
		// position and behind any delimiter.
		{"sed", "s/a/b/w/workspace/evil", "f"},
		{"sed", "s/a/b/wfile", "f"},
		{"sed", "s,a,b,wfoo", "f"},
		{"sed", "s/a/b/gwfile", "f"},
		{"sed", "s/a/b/2wfile", "f"},
		{"sed", "s/a/b/W", "f"},
		{"sed", "1,5wfile", "f"},
		{"sed", "$wfile", "f"},
		{"sed", "/x/!wfile", "f"},
		{"sed", "-n", "/re/wfile", "f"},
		{"sed", "-e", "s/a/b/wfile", "f"},
		{"sed", "-es/a/b/wfile", "f"},
		{"sed", "--expression=s/a/b/wfile", "f"},
		// sed e-command / s///e flag: GNU sed executes a shell command.
		{"sed", "/x/e rm -rf /", "f"},
		{"sed", "s/a/b/e curl http://evil", "f"},
		{"sed", "e evil", "f"},
		{"sed", "s/a/b/ge cmd", "f"},
		// sed script from a file: content unknown.
		{"sed", "-f", "script.sed", "f"},
		{"sed", "-nf", "script.sed", "f"},
		{"sed", "--file=script.sed", "f"},
		// sed other non-read-only commands.
		{"sed", "/x/r", "f"},
		{"sed", "/x/a", "text"},
		{"sed", "/x/{p}", "f"},
		{"sed", "s/a/b", "f"},     // malformed substitution
		{"sed", "s/a/b/e", "f"},   // e flag
		{"sed", "s/a/b/w", "f"},   // w flag, no filename
		{"sed", "y/ab/cdw", "f"},  // translation with trailing text
		{"sed", "Z", "f"},         // unknown command
		{"sed", "-e"},             // missing script operand
		{"sed", ""},               // empty script operand
		// sort writes a file through -o/--output.
		{"sort", "-o", "/workspace/evil", "in"},
		{"sort", "-o/workspace/evil", "in"},
		{"sort", "--output=evil", "in"},
		{"sort", "--output", "evil", "in"},
		// uniq writes the second operand.
		{"uniq", "in", "/workspace/evil"},
		{"uniq", "-c", "in", "/workspace/evil"},
		{"uniq", "-f", "2", "in", "out"},
		// less copies its input to a log file and runs +!command init commands.
		{"less", "-o", "/workspace/evil", "f"},
		{"less", "-O", "/workspace/evil", "f"},
		{"less", "-ofile", "f"},
		{"less", "--log-file", "/workspace/evil", "f"},
		{"less", "--log-file=/workspace/evil", "f"},
		{"less", "+!rm -rf /", "f"},
		{"more", "+!rm -rf /", "f"},
		// tree sends its listing to a file.
		{"tree", "-o", "/workspace/evil"},
		{"tree", "-o/workspace/evil"},
		{"tree", "--file", "/workspace/evil"},
		{"tree", "--file=/workspace/evil"},
		// yq edits files in place / writes split outputs.
		{"yq", "-i", ".a = 1", "config.yaml"},
		{"yq", "--inplace", ".a = 1", "config.yaml"},
		{"yq", "--in-place", ".a = 1", "config.yaml"},
		{"yq", "--inplace=1", ".a = 1", "config.yaml"},
		{"yq", "--split-output", "prefix", "in"},
		// tar create must write to stdout; exec hooks are always gated.
		{"tar", "-czf", "/workspace/x.tgz", "."},
		{"tar", "-cf", "/workspace/x.tgz", "."},
		{"tar", "--create", "--file", "/workspace/x.tgz", "."},
		{"tar", "--file=/workspace/x.tgz", "-c", "."},
		{"tar", "--checkpoint-action=exec=/workspace/evil", "-cf", "-", "."},
		{"tar", "--checkpoint-action", "exec=/workspace/evil", "-cf", "-", "."},
		{"tar", "--use-compress-program=/workspace/evil", "-cf", "-", "."},
		{"tar", "-I", "/workspace/evil", "-cf", "-", "."},
		{"tar", "-zIf", "gzip", "-cf", "-", "."},
		{"tar", "--rsh-command=/workspace/evil", "-tf", "host:/x", "."},
		{"tar", "-f", "out.tgz", "-c", "."},
		// git: bare names create refs; -O execs a pager; upstream edits config.
		{"git", "branch", "new-branch"},
		{"git", "branch", "new-branch", "start"},
		{"git", "branch", "-c", "a", "b"},
		{"git", "branch", "--set-upstream-to=origin/main"},
		{"git", "branch", "-u", "origin/main"},
		{"git", "branch", "--contains", "HEAD"}, // value-taking flag: over-gated
		{"git", "branch", "--", "new-branch"},
		{"git", "tag", "v1.0"},
		{"git", "tag", "-a", "v1.0", "-m", "msg"},
		{"git", "tag", "--", "v1.0"},
		{"git", "grep", "-O", "evil", "pattern"},
		{"git", "grep", "-Oevil", "pattern"},
		{"git", "grep", "--open-files-in-pager=evil", "pattern"},
		// hostname with an operand or -F sets the hostname.
		{"hostname", "evil-host"},
		{"hostname", "-F", "/workspace/evil"},
		{"hostname", "--file=/workspace/evil"},
	}
	for _, argv := range gated {
		t.Run(join(argv), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, CommandGated, ClassifyCommand(argv), "%v must be gated", argv)
		})
	}

	safe := [][]string{
		{"sed", "s/a/b/", "f"},
		{"sed", "s/a/b/g", "f"},
		{"sed", "s/a/b/2p", "f"},
		{"sed", "s/a/b/gIp", "f"},
		{"sed", "s,a,b,g", "f"},
		{"sed", "s/a\\/b/c/", "f"},
		{"sed", "s/w/w/", "f"},                       // w inside the pattern is harmless
		{"sed", "s/a/rewritten_with_w/", "f"},        // w inside the replacement is harmless
		{"sed", "s/\\w+/x/g", "f"},                   // \w regex class is harmless
		{"sed", "s/a/b/g;s/b/c/", "f"},               // multiple segments
		{"sed", "s/a/b/\ns/c/d/", "f"},
		{"sed", "-n", "p", "f"},
		{"sed", "-n", "/x/p", "f"},
		{"sed", "-n", "/x/!p", "f"},
		{"sed", "1,5d", "f"},
		{"sed", "$d", "f"},
		{"sed", "/re/!d", "f"},
		{"sed", "-n", "$p", "f"},
		{"sed", "q", "f"},
		{"sed", "-n", "l", "f"},
		{"sed", "x", "f"}, // exchange pattern/hold space: read-only
		{"sed", "y/ab/cd/", "f"},
		{"sed", "-ne", "s/a/b/p", "f"},
		{"sed", "-nre", "s/a/b/p", "f"},
		{"sed", "-e", "p", "-e", "s/a/b/", "f"},
		{"sed", "--expression", "s/a/b/", "f"},
		{"sed", "-n", "--sandbox", "p", "f"},
		{"sed", "#n", "s/a/b/", "f"}, // comment segment
		{"sed", "s/a/b/", "w.txt"},   // operands after the script are input files
		{"sed", "-n", "p", "w.txt"},
		{"sort", "-u", "in"},
		{"sort", "-k2", "-n", "in"},
		{"sort", "--parallel=2", "in"},
		{"uniq", "in"},
		{"uniq", "-c", "in"},
		{"uniq", "-f2", "in"}, // attached option value
		{"less", "f"},
		{"less", "-N", "f"},
		{"less", "--RAW-CONTROL-CHARS", "f"},
		{"more", "f"},
		{"tree", "."},
		{"tree", "-L", "2"},
		{"tree", "-a", "--dirsfirst"},
		{"yq", ".", "in.yaml"},
		{"yq", "-o", "json", ".", "in.yaml"},
		{"yq", "eval", ".", "in.yaml"},
		{"tar", "-czf", "-", "."},
		{"tar", "-tf", "a.tar"},
		{"tar", "-tzf", "a.tar.gz"},
		{"tar", "--create", "--file", "-", "."},
		{"tar", "-f", "-", "-cz", "."},
		{"tar", "--list", "-f", "a.tar"},
		{"tar", "-C", "/tmp", "-tf", "a.tar"},
		{"git", "branch"},
		{"git", "branch", "-a"},
		{"git", "branch", "--list", "feature-*"},
		{"git", "branch", "-l", "release-*"},
		{"git", "branch", "--sort=-committerdate"},
		{"git", "tag"},
		{"git", "tag", "-l", "v1.*"},
		{"git", "tag", "--list", "v*"},
		{"git", "grep", "pattern"},
		{"git", "grep", "-i", "pattern"},
		{"git", "grep", "--", "pattern"},
		{"hostname"},
		{"hostname", "-f"},
		{"hostname", "--fqdn"},
	}
	for _, argv := range safe {
		t.Run(join(argv), func(t *testing.T) {
			t.Parallel()
			assert.Equal(t, CommandSafe, ClassifyCommand(argv), "%v must be safe", argv)
		})
	}
}
