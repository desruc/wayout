package logging

import (
	"context"
	"encoding"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"reflect"
	"regexp"
	"strings"
)

const redactedText = "redacted"

func New(output io.Writer, level slog.Level) *slog.Logger {
	textHandler := slog.NewTextHandler(output, &slog.HandlerOptions{Level: level})
	if level > slog.LevelDebug {
		return slog.New(redactingHandler{inner: textHandler})
	}

	logger := slog.New(textHandler)
	logger.Warn("debug logging is on, so logs include IP addresses; set WAYOUT_LOG_LEVEL=info to redact them")
	return logger
}

type redactingHandler struct {
	inner slog.Handler
}

func (handler redactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return handler.inner.Enabled(ctx, level)
}

func (handler redactingHandler) Handle(ctx context.Context, record slog.Record) error {
	redactedRecord := slog.NewRecord(record.Time, record.Level, scrubText(record.Message), record.PC)
	record.Attrs(func(attr slog.Attr) bool {
		redactedRecord.AddAttrs(redactAttr(attr))
		return true
	})
	return handler.inner.Handle(ctx, redactedRecord)
}

func (handler redactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	return redactingHandler{inner: handler.inner.WithAttrs(redactAttrs(attrs))}
}

func (handler redactingHandler) WithGroup(name string) slog.Handler {
	return redactingHandler{inner: handler.inner.WithGroup(scrubText(name))}
}

func redactAttrs(attrs []slog.Attr) []slog.Attr {
	redactedAttrs := make([]slog.Attr, len(attrs))
	for index, attr := range attrs {
		redactedAttrs[index] = redactAttr(attr)
	}
	return redactedAttrs
}

func redactAttr(attr slog.Attr) slog.Attr {
	return slog.Attr{Key: scrubText(attr.Key), Value: redactValue(attr.Value)}
}

func redactValue(value slog.Value) slog.Value {
	resolvedValue := value.Resolve()
	switch resolvedValue.Kind() {
	case slog.KindString:
		return slog.StringValue(scrubText(resolvedValue.String()))
	case slog.KindGroup:
		return slog.GroupValue(redactAttrs(resolvedValue.Group())...)
	case slog.KindAny:
		switch resolvedValue.Any().(type) {
		case netip.Addr, netip.AddrPort, net.IP:
			return slog.StringValue(redactedText)
		}
		return slog.StringValue(scrubText(textHandlerFormat(resolvedValue.Any())))
	default:
		return resolvedValue
	}
}

func textHandlerFormat(anyValue any) (formattedText string) {
	defer func() {
		if recovered := recover(); recovered != nil {
			if reflectedValue := reflect.ValueOf(anyValue); reflectedValue.Kind() == reflect.Pointer && reflectedValue.IsNil() {
				formattedText = "<nil>"
				return
			}
			formattedText = fmt.Sprintf("!PANIC: %v", recovered)
		}
	}()
	if textMarshaler, ok := anyValue.(encoding.TextMarshaler); ok {
		text, err := textMarshaler.MarshalText()
		if err != nil {
			return fmt.Sprintf("!ERROR:%v", err)
		}
		return string(text)
	}
	if byteSlice, ok := anyValue.([]byte); ok {
		return string(byteSlice)
	}
	return fmt.Sprintf("%+v", anyValue)
}

const longestAddressLength = len("ffff:ffff:ffff:ffff:ffff:ffff:255.255.255.255")

var addressCandidatePattern = regexp.MustCompile(`[0-9A-Fa-f.:]*[.:][0-9A-Fa-f.:]*`)

func scrubText(text string) string {
	return addressCandidatePattern.ReplaceAllStringFunc(text, scrubCandidate)
}

func scrubCandidate(candidate string) string {
	var scrubbed strings.Builder
	for start := 0; start < len(candidate); {
		end := longestAddressEnd(candidate, start)
		if end == start {
			scrubbed.WriteByte(candidate[start])
			start++
			continue
		}
		scrubbed.WriteString(redactedText)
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
