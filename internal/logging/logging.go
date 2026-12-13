package logging

import (
	"io"
	"log/slog"
	"net/netip"
	"regexp"
	"strings"
)

func New(output io.Writer, level slog.Level) *slog.Logger {
	options := &slog.HandlerOptions{Level: level}
	if level > slog.LevelDebug {
		return slog.New(slog.NewTextHandler(scrubbingWriter{output: output}, options))
	}

	logger := slog.New(slog.NewTextHandler(output, options))
	logger.Warn("debug logging is on, so logs include IP addresses; set WAYOUT_LOG_LEVEL=info to redact them")
	return logger
}

// slog.TextHandler writes each record in a single Write call, so an address
// is never split across two calls.
type scrubbingWriter struct {
	output io.Writer
}

func (writer scrubbingWriter) Write(line []byte) (int, error) {
	scrubbedLine := addressCandidatePattern.ReplaceAllStringFunc(string(line), scrubCandidate)
	if _, err := io.WriteString(writer.output, scrubbedLine); err != nil {
		return 0, err
	}
	return len(line), nil
}

const longestAddressLength = len("ffff:ffff:ffff:ffff:ffff:ffff:255.255.255.255")

var addressCandidatePattern = regexp.MustCompile(`[0-9A-Fa-f.:]*[.:][0-9A-Fa-f.:]*`)

func scrubCandidate(candidate string) string {
	var scrubbed strings.Builder
	for start := 0; start < len(candidate); {
		end := longestAddressEnd(candidate, start)
		if end == start {
			scrubbed.WriteByte(candidate[start])
			start++
			continue
		}
		scrubbed.WriteString("<redacted>")
		start = end
	}
	return scrubbed.String()
}

func longestAddressEnd(candidate string, start int) int {
	for end := min(len(candidate), start+longestAddressLength); end > start; end-- {
		if _, err := netip.ParseAddr(candidate[start:end]); err == nil {
			return end
		}
	}
	return start
}
