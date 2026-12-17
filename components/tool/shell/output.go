package shell

import (
	"bytes"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"github.com/webcenter-fr/eino-ext/libs/toolkit/redact"
)

// lossyReplacement replaces invalid UTF-8 sequences and NUL bytes in
// LLM-facing output. RawExec keeps the exact captured bytes.
const lossyReplacement = "\uFFFD"

// formatResult renders a finished execution as LLM-facing lines: filtered
// stdout, an explicit stderr frame, the exit status, and truncation/lossiness
// markers. Empty successful output yields one empty chunk so stream
// concatenation cannot fail.
//
// stdoutFilter applies to stdout only; stderr stays unfiltered so failures
// remain diagnosable. maxLines and maxBytes are per stream; zero means
// unbounded (legacy behavior).
func formatResult(
	result execResult,
	stdoutFilter *regexp.Regexp,
	maxLines, maxBytes int,
	redactSecrets bool,
) []string {
	lines := make([]string, 0, 16)

	lines = append(lines, presentStream(
		"stdout", result.Stdout, result.StdoutTotal, result.StdoutTruncated,
		stdoutFilter, maxLines, maxBytes, redactSecrets,
	)...)

	if len(result.Stderr) > 0 || result.StderrTruncated {
		lines = append(lines, "[stderr]")
		lines = append(lines, presentStream(
			"stderr", result.Stderr, result.StderrTotal, result.StderrTruncated,
			nil, maxLines, maxBytes, redactSecrets,
		)...)
	}

	if result.ExitCode != 0 {
		lines = append(lines, fmt.Sprintf("[exit code: %d]", result.ExitCode))
	}

	if len(lines) == 0 {
		return []string{""}
	}
	return lines
}

// presentStream applies redaction, sanitization, filtering, and byte/line
// limits to one captured stream and appends explicit markers describing
// anything the model is not seeing in full.
func presentStream(
	name string,
	data []byte,
	total int64,
	captureTruncated bool,
	filter *regexp.Regexp,
	maxLines, maxBytes int,
	redactSecrets bool,
) []string {
	text := string(data)
	if redactSecrets {
		text = redact.Text(text)
	}
	text, lossy := sanitizeText(text)

	lines := splitLines(text)
	if filter != nil {
		filtered := make([]string, 0, len(lines))
		for _, line := range lines {
			if filter.MatchString(line) {
				filtered = append(filtered, line)
			}
		}
		lines = filtered
	}

	totalLines := len(lines)
	lineLimited := false
	if maxLines > 0 && len(lines) > maxLines {
		lines = lines[:maxLines]
		lineLimited = true
	}

	byteLimited := false
	keptBytes := 0
	if maxBytes > 0 {
		keptBytes = 0
		for i, line := range lines {
			keptBytes += len(line) + 1
			if keptBytes > maxBytes {
				lines = lines[:i]
				keptBytes -= len(line) + 1
				byteLimited = true
				break
			}
		}
	}

	capturedBytes := len(data)
	capturedTotal := total
	if capturedTotal < int64(capturedBytes) {
		capturedTotal = int64(capturedBytes)
	}
	if maxBytes == 0 {
		keptBytes = capturedBytes
	}

	out := make([]string, 0, len(lines)+3)
	out = append(out, lines...)

	if captureTruncated {
		out = append(out, fmt.Sprintf(
			"[%s capture truncated: retained %d of %d bytes; refine the command or filterPattern to reduce output]",
			name, capturedBytes, capturedTotal,
		))
	}
	if lineLimited || byteLimited {
		out = append(out, fmt.Sprintf(
			"[%s truncated: showing %d of %d lines and %d of %d bytes; refine the command (head, jq, rg) or filterPattern]",
			name, len(lines), totalLines, keptBytes, capturedTotal,
		))
	}
	if lossy {
		out = append(out, fmt.Sprintf(
			"[%s contained invalid UTF-8 or NUL bytes; shown with replacement characters]",
			name,
		))
	}

	return out
}

// splitLines splits captured output into lines without a token-size limit, so a
// line longer than 64 KiB is never silently dropped. A trailing newline does
// not produce a trailing empty line, and CRLF endings are normalized.
func splitLines(text string) []string {
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}

// sanitizeText replaces NUL bytes and invalid UTF-8 with an explicit
// replacement character. It reports whether the text was modified so the caller
// can tell the model that the output is lossy.
func sanitizeText(text string) (string, bool) {
	lossy := false
	if strings.ContainsRune(text, 0) {
		text = strings.ReplaceAll(text, "\x00", lossyReplacement)
		lossy = true
	}
	if !utf8.ValidString(text) {
		text = strings.ToValidUTF8(text, lossyReplacement)
		lossy = true
	}
	return text, lossy
}

// boundedBuffer captures at most limit bytes of a stream while draining every
// write, so a slow consumer never backpressures the remote process. Beyond the
// limit it only counts bytes and flags truncation; it never retains a second
// copy of the output.
type boundedBuffer struct {
	buf       bytes.Buffer
	limit     int
	total     int64
	truncated bool
}

// Write implements io.Writer. It always reports the full length so the caller
// keeps draining, and stores only the bytes that fit under the limit.
func (w *boundedBuffer) Write(p []byte) (int, error) {
	w.total += int64(len(p))
	if w.limit <= 0 {
		w.buf.Write(p)
		return len(p), nil
	}

	remaining := w.limit - w.buf.Len()
	if remaining <= 0 {
		w.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		w.buf.Write(p[:remaining])
		w.truncated = true
		return len(p), nil
	}
	w.buf.Write(p)
	return len(p), nil
}

// Bytes returns the captured bytes. The buffer is never written again after the
// stream completes, so no defensive copy is needed.
func (w *boundedBuffer) Bytes() []byte {
	return w.buf.Bytes()
}
