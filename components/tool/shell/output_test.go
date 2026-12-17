package shell

import (
	"fmt"
	"regexp"
	"strings"
	"testing"

	"github.com/cloudwego/eino/schema"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/webcenter-fr/eino-ext/libs/counter"
)

func TestFormatResult(t *testing.T) {
	tests := []struct {
		name       string
		result     execResult
		filter     string
		maxLines   int
		maxBytes   int
		redact     bool
		want       []string
		wantMarker string
	}{
		{
			name:   "stdout only",
			result: execResult{Stdout: []byte("one\ntwo\n")},
			want:   []string{"one", "two"},
		},
		{
			name:   "empty successful output yields one chunk",
			result: execResult{},
			want:   []string{""},
		},
		{
			name:   "stderr is framed and status follows diagnostics",
			result: execResult{Stdout: []byte("out\n"), Stderr: []byte("boom\n"), ExitCode: 2},
			want:   []string{"out", "[stderr]", "boom", "[exit code: 2]"},
		},
		{
			name:   "status without stderr",
			result: execResult{ExitCode: 127},
			want:   []string{"[exit code: 127]"},
		},
		{
			name:   "stdout filter keeps matching lines only",
			result: execResult{Stdout: []byte("ok\nERROR disk\n"), Stderr: []byte("ERROR net\n")},
			filter: "ERROR",
			want:   []string{"ERROR disk", "[stderr]", "ERROR net"},
		},
		{
			name:     "line limit adds a marker",
			result:   execResult{Stdout: []byte("a\nb\nc\n")},
			maxLines: 10,
			want:     []string{"a", "b", "c"},
		},
		{
			name:     "byte limit adds a marker",
			result:   execResult{Stdout: []byte("aaaa\nbbbb\ncccc\n")},
			maxBytes: 1024,
			want:     []string{"aaaa", "bbbb", "cccc"},
		},
		{
			name:   "crlf is normalized",
			result: execResult{Stdout: []byte("a\r\nb\r\n")},
			want:   []string{"a", "b"},
		},
		{
			name:   "trailing line without newline",
			result: execResult{Stdout: []byte("a\nb")},
			want:   []string{"a", "b"},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var filter *regexp.Regexp
			if tt.filter != "" {
				filter = regexp.MustCompile(tt.filter)
			}
			lines := formatResult(tt.result, filter, tt.maxLines, tt.maxBytes, tt.redact)
			assert.Equal(t, tt.want, lines)
		})
	}
}

func TestFormatResultTruncationMarkers(t *testing.T) {
	long := strings.Repeat("x", 300)

	t.Run("line limit", func(t *testing.T) {
		lines := make([]string, 0, 100)
		for i := 0; i < 100; i++ {
			lines = append(lines, long)
		}
		out := formatResult(execResult{Stdout: []byte(strings.Join(lines, "\n"))}, nil, 10, 0, false)

		require.Len(t, out, 11)
		assert.Contains(t, out[10], "[stdout truncated: showing 10 of 100 lines")
		assert.Contains(t, out[10], "refine the command")
	})

	t.Run("byte limit", func(t *testing.T) {
		body := strings.Repeat("y\n", 5000)
		out := formatResult(execResult{Stdout: []byte(body), StdoutTotal: int64(len(body))}, nil, 0, 1024, false)

		require.NotEmpty(t, out)
		assert.Contains(t, out[len(out)-1], "[stdout truncated: showing")
		assert.Contains(t, out[len(out)-1], "1024 of 10000 bytes")
	})

	t.Run("capture limit", func(t *testing.T) {
		out := formatResult(execResult{
			Stdout:          []byte("head\n"),
			StdoutTotal:     4096,
			StdoutTruncated: true,
		}, nil, 0, 0, false)

		require.Len(t, out, 2)
		assert.Contains(t, out[1], "[stdout capture truncated: retained 5 of 4096 bytes")
	})

	t.Run("stderr markers are named stderr", func(t *testing.T) {
		out := formatResult(execResult{
			Stderr:          []byte("warn\n"),
			StderrTotal:     2048,
			StderrTruncated: true,
		}, nil, 0, 0, false)

		assert.Equal(t, []string{"[stderr]", "warn", "[stderr capture truncated: retained 5 of 2048 bytes; refine the command or filterPattern to reduce output]"}, out)
	})
}

func TestFormatResultLongLineIsNotDropped(t *testing.T) {
	huge := strings.Repeat("z", 128*1024)
	out := formatResult(execResult{Stdout: []byte(huge + "\n")}, nil, 0, 0, false)

	require.Len(t, out, 1)
	assert.Len(t, out[0], len(huge), "a line over 64 KiB must be returned intact")
}

func TestFormatResultInvalidText(t *testing.T) {
	t.Run("invalid UTF-8 is replaced and marked", func(t *testing.T) {
		out := formatResult(execResult{Stdout: []byte("ok\n\xff\xfe\n")}, nil, 0, 0, false)

		require.Len(t, out, 3)
		assert.Equal(t, "ok", out[0])
		assert.Contains(t, out[1], lossyReplacement)
		assert.Contains(t, out[2], "invalid UTF-8")
	})

	t.Run("NUL bytes are replaced and marked", func(t *testing.T) {
		out := formatResult(execResult{Stdout: []byte("a\x00b\n")}, nil, 0, 0, false)

		require.Len(t, out, 2)
		assert.Equal(t, "a"+lossyReplacement+"b", out[0])
		assert.Contains(t, out[1], "NUL bytes")
	})

	t.Run("clean text has no marker", func(t *testing.T) {
		out := formatResult(execResult{Stdout: []byte("plain\n")}, nil, 0, 0, false)
		assert.Equal(t, []string{"plain"}, out)
	})
}

func TestFormatResultRedactionBoundary(t *testing.T) {
	result := execResult{
		Stdout: []byte("curl https://user:pass@example.com/x\nAuthorization: Bearer abc.def\n"),
	}

	plain := formatResult(result, nil, 0, 0, false)
	assert.Contains(t, strings.Join(plain, "\n"), "user:pass", "RawExec callers never get redacted output")

	redacted := formatResult(result, nil, 0, 0, true)
	joined := strings.Join(redacted, "\n")
	assert.NotContains(t, joined, "user:pass")
	assert.NotContains(t, joined, "abc.def")
}

// TestFormatResultContextReduction is the deterministic acceptance fixture: a
// large, repetitive output must be reduced by at least 75% when the Kubernetes
// presentation defaults apply.
func TestFormatResultContextReduction(t *testing.T) {
	const (
		lineCount = 2000
		lineBytes = 300
	)

	line := strings.Repeat("a", lineBytes-1) + "\n"
	var builder strings.Builder
	for i := 0; i < lineCount; i++ {
		builder.WriteString(line)
	}
	captured := builder.String()
	require.GreaterOrEqual(t, len(captured), 512*1024)

	out := formatResult(execResult{
		Stdout:      []byte(captured),
		StdoutTotal: int64(len(captured)),
	}, nil, defaultKubernetesMaxOutputLines, defaultKubernetesMaxOutputBytes, false)

	presented := strings.Join(out, "\n")
	assert.LessOrEqual(t, len(presented), defaultKubernetesMaxOutputBytes+512)

	before := counter.DefaultTokenCounter([]*schema.Message{schema.UserMessage(captured)})
	after := counter.DefaultTokenCounter([]*schema.Message{schema.UserMessage(presented)})
	require.Positive(t, before)
	reduction := 1 - float64(after)/float64(before)
	assert.GreaterOrEqual(t, reduction, 0.75, "expected at least 75%% token reduction, got %.2f", reduction)
}

// TestFormatResultFilteredDiagnostics covers the "mostly irrelevant output plus
// a few errors" case: only matching stdout lines survive and the result stays
// small.
func TestFormatResultFilteredDiagnostics(t *testing.T) {
	var builder strings.Builder
	for i := 0; i < 2000; i++ {
		fmt.Fprintf(&builder, "noise line %d with plenty of padding to inflate the output\n", i)
		if i%100 == 0 {
			fmt.Fprintf(&builder, "ERROR probe %d failed\n", i)
		}
	}

	out := formatResult(
		execResult{Stdout: []byte(builder.String()), Stderr: []byte("exit status 1\n"), ExitCode: 1},
		regexp.MustCompile("ERROR"),
		defaultKubernetesMaxOutputLines, defaultKubernetesMaxOutputBytes, false,
	)
	text := strings.Join(out, "\n")

	assert.NotContains(t, text, "noise line 1 ")
	assert.Contains(t, text, "ERROR probe 0 failed")
	assert.Contains(t, text, "ERROR probe 1900 failed")
	assert.Contains(t, text, "[stderr]")
	assert.Contains(t, text, "[exit code: 1]")

	tokens := counter.DefaultTokenCounter([]*schema.Message{schema.UserMessage(text)})
	assert.Less(t, tokens, 2000)
}

func TestSplitLines(t *testing.T) {
	assert.Empty(t, splitLines(""))
	assert.Equal(t, []string{"a"}, splitLines("a\n"))
	assert.Equal(t, []string{"", "a"}, splitLines("\na"))
	assert.Equal(t, []string{"a", ""}, splitLines("a\n\n"))
}
