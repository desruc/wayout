package logging_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net"
	"net/netip"
	"reflect"
	"strings"
	"testing"
	"testing/quick"
	"time"

	"github.com/desruc/wayout/internal/logging"
)

func TestAddressesAreRedactedUnlessDebug(t *testing.T) {
	levels := []struct {
		configuredLevel  slog.Level
		wantAddressShown bool
	}{
		{slog.LevelInfo, false},
		{slog.LevelWarn, false},
		{slog.LevelError, false},
		{slog.LevelDebug, true},
	}

	for _, level := range levels {
		t.Run(level.configuredLevel.String(), func(t *testing.T) {
			addressShownAsWanted := func(call logCall) bool {
				var output bytes.Buffer
				call.logTo(logging.New(&output, level.configuredLevel))
				return call.addressShownIn(output.String()) == level.wantAddressShown
			}
			if err := quick.Check(addressShownAsWanted, &quick.Config{MaxCount: 20000}); err != nil {
				t.Error(err)
			}
		})
	}
}

func TestRedactedOutput(t *testing.T) {
	tests := []struct {
		name string
		log  func(*slog.Logger)
		want string
	}{
		{
			name: "network error keeps the port",
			log: func(logger *slog.Logger) {
				logger.Info("probe failed", "err", errors.New("dial tcp 192.0.2.1:443: i/o timeout"))
			},
			want: `msg="probe failed" err="dial tcp redacted:443: i/o timeout"`,
		},
		{
			name: "IPv6 endpoint keeps its brackets",
			log:  func(logger *slog.Logger) { logger.Info("connect [2001:db8::1]:51413") },
			want: `msg="connect [redacted]:51413"`,
		},
		{
			name: "address types are replaced whole",
			log: func(logger *slog.Logger) {
				logger.Info("route", "exit", netip.MustParseAddrPort("198.51.100.7:1080"), "home", net.ParseIP("203.0.113.9"))
			},
			want: `msg=route exit=redacted home=redacted`,
		},
		{
			name: "nil pointer to a TextMarshaler logs as nil",
			log: func(logger *slog.Logger) {
				logger.Info("exit check", "exit", (*netip.Addr)(nil), "checked", (*time.Time)(nil))
			},
			want: `msg="exit check" exit=<nil> checked=<nil>`,
		},
		{
			name: "panicking TextMarshaler logs its redacted panic",
			log:  func(logger *slog.Logger) { logger.Info("route", "exit", panickingMarshaler{}) },
			want: `msg=route exit="!PANIC: no route to redacted"`,
		},
		{
			name: "text without addresses is unchanged",
			log: func(logger *slog.Logger) {
				logger.Info("refresh", "version", "v1.2.3", "clock", "12:34:56.789", "mac", "aa:bb:cc:dd:ee:ff",
					"image", "sha256:4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945")
			},
			want: `msg=refresh version=v1.2.3 clock=12:34:56.789 mac=aa:bb:cc:dd:ee:ff image=sha256:4f53cda18c2baa0c0354bb5f9a3ecbe5ed12ab4d8e11ba873c2f11161202b945`,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var output bytes.Buffer
			test.log(logging.New(&output, slog.LevelInfo))

			if !strings.Contains(output.String(), test.want+"\n") {
				t.Errorf("output = %q, want it to end with %q", output.String(), test.want)
			}
		})
	}
}

func TestDebugWarnsThatAddressesAreLogged(t *testing.T) {
	for _, level := range []slog.Level{slog.LevelDebug, slog.LevelInfo} {
		var output bytes.Buffer
		logging.New(&output, level)

		warned := strings.Contains(output.String(), "level=WARN msg=\"debug logging is on, so logs include IP addresses")
		if warned != (level == slog.LevelDebug) {
			t.Errorf("at %s, warned = %t, output = %q", level, warned, output.String())
		}
	}
}

type logCall struct {
	address        netip.Addr
	surroundedText string
	recordLevel    slog.Level
	placement      placement
}

type placement struct {
	name string
	log  func(logger *slog.Logger, level slog.Level, address netip.Addr, surroundedText string)
}

func (call logCall) logTo(logger *slog.Logger) {
	call.placement.log(logger, call.recordLevel, call.address, call.surroundedText)
}

func (call logCall) addressShownIn(output string) bool {
	return strings.Contains(output, call.address.String()) ||
		strings.Contains(output, net.IP(call.address.AsSlice()).String())
}

func (call logCall) GoString() string {
	return fmt.Sprintf("%s at %s, address %s in %q", call.placement.name, call.recordLevel, call.address, call.surroundedText)
}

func (logCall) Generate(random *rand.Rand, _ int) reflect.Value {
	address := randomAddress(random)
	return reflect.ValueOf(logCall{
		address:        address,
		surroundedText: randomText(random) + address.String() + randomText(random),
		recordLevel:    []slog.Level{slog.LevelInfo, slog.LevelWarn, slog.LevelError}[random.Intn(3)],
		placement:      placements[random.Intn(len(placements))],
	})
}

var placements = buildPlacements()

func buildPlacements() []placement {
	ctx := context.Background()
	textPlacements := []placement{
		{"message", func(logger *slog.Logger, level slog.Level, _ netip.Addr, text string) {
			logger.Log(ctx, level, text)
		}},
		{"attribute key", func(logger *slog.Logger, level slog.Level, _ netip.Addr, text string) {
			logger.Log(ctx, level, "message", text, "value")
		}},
		{"group name", func(logger *slog.Logger, level slog.Level, _ netip.Addr, text string) {
			logger.Log(ctx, level, "message", slog.Group(text, "key", "value"))
		}},
		{"WithGroup name", func(logger *slog.Logger, level slog.Level, _ netip.Addr, text string) {
			logger.WithGroup(text).Log(ctx, level, "message", "key", "value")
		}},
	}

	values := []struct {
		name  string
		value func(address netip.Addr, text string) slog.Value
	}{
		{"string", func(_ netip.Addr, text string) slog.Value { return slog.StringValue(text) }},
		{"netip.Addr", func(address netip.Addr, _ string) slog.Value { return slog.AnyValue(address) }},
		{"netip.AddrPort", func(address netip.Addr, _ string) slog.Value {
			return slog.AnyValue(netip.AddrPortFrom(address, 443))
		}},
		{"net.IP", func(address netip.Addr, _ string) slog.Value { return slog.AnyValue(net.IP(address.AsSlice())) }},
		{"error", func(_ netip.Addr, text string) slog.Value {
			return slog.AnyValue(fmt.Errorf("probe: %w", errors.New(text)))
		}},
		{"net.OpError", func(address netip.Addr, _ string) slog.Value {
			return slog.AnyValue(&net.OpError{
				Op:   "dial",
				Net:  "tcp",
				Addr: &net.TCPAddr{IP: address.AsSlice(), Port: 443},
				Err:  errors.New("i/o timeout"),
			})
		}},
		{"Stringer", func(_ netip.Addr, text string) slog.Value { return slog.AnyValue(textStringer(text)) }},
		{"struct", func(address netip.Addr, _ string) slog.Value {
			return slog.AnyValue(struct{ Destination netip.Addr }{address})
		}},
		{"byte slice", func(_ netip.Addr, text string) slog.Value { return slog.AnyValue([]byte(text)) }},
	}

	deliveries := []struct {
		name string
		log  func(logger *slog.Logger, level slog.Level, value slog.Value)
	}{
		{"attribute", func(logger *slog.Logger, level slog.Level, value slog.Value) {
			logger.LogAttrs(ctx, level, "message", slog.Attr{Key: "key", Value: value})
		}},
		{"key-value argument", func(logger *slog.Logger, level slog.Level, value slog.Value) {
			logger.Log(ctx, level, "message", "key", value)
		}},
		{"With attribute", func(logger *slog.Logger, level slog.Level, value slog.Value) {
			logger.With(slog.Attr{Key: "key", Value: value}).Log(ctx, level, "message")
		}},
		{"Group attribute", func(logger *slog.Logger, level slog.Level, value slog.Value) {
			logger.LogAttrs(ctx, level, "message", slog.Group("outer", slog.Group("inner", slog.Attr{Key: "key", Value: value})))
		}},
		{"WithGroup attribute", func(logger *slog.Logger, level slog.Level, value slog.Value) {
			logger.WithGroup("group").LogAttrs(ctx, level, "message", slog.Attr{Key: "key", Value: value})
		}},
		{"WithGroup With attribute", func(logger *slog.Logger, level slog.Level, value slog.Value) {
			logger.WithGroup("group").With(slog.Attr{Key: "key", Value: value}).Log(ctx, level, "message")
		}},
		{"LogValuer attribute", func(logger *slog.Logger, level slog.Level, value slog.Value) {
			logger.LogAttrs(ctx, level, "message", slog.Any("key", valuer{value}))
		}},
		{"LogValuer group", func(logger *slog.Logger, level slog.Level, value slog.Value) {
			logger.LogAttrs(ctx, level, "message", slog.Any("key", valuer{slog.GroupValue(slog.Any("inner", valuer{value}))}))
		}},
		{"With LogValuer", func(logger *slog.Logger, level slog.Level, value slog.Value) {
			logger.With("key", valuer{value}).Log(ctx, level, "message")
		}},
	}

	allPlacements := textPlacements
	for _, value := range values {
		for _, delivery := range deliveries {
			allPlacements = append(allPlacements, placement{
				name: value.name + " as " + delivery.name,
				log: func(logger *slog.Logger, level slog.Level, address netip.Addr, text string) {
					delivery.log(logger, level, value.value(address, text))
				},
			})
		}
	}
	return allPlacements
}

type panickingMarshaler struct{}

func (panickingMarshaler) MarshalText() ([]byte, error) {
	panic("no route to 192.0.2.1")
}

type textStringer string

func (stringer textStringer) String() string {
	return "endpoint " + string(stringer)
}

type valuer struct {
	value slog.Value
}

func (valuer valuer) LogValue() slog.Value {
	return valuer.value
}

func randomAddress(random *rand.Rand) netip.Addr {
	switch random.Intn(3) {
	case 0:
		var octets [4]byte
		for index := range octets {
			octets[index] = byte(randomBiased(random, 0xff))
		}
		return netip.AddrFrom4(octets)
	case 1:
		octets := [4]byte{byte(random.Intn(256)), byte(random.Intn(256)), byte(random.Intn(256)), byte(random.Intn(256))}
		return netip.AddrFrom16(netip.AddrFrom4(octets).As16())
	default:
		var bytes [16]byte
		for index := 0; index < 16; index += 2 {
			group := randomBiased(random, 0xffff)
			bytes[index], bytes[index+1] = byte(group>>8), byte(group)
		}
		return netip.AddrFrom16(bytes)
	}
}

func randomBiased(random *rand.Rand, maximum int) int {
	switch random.Intn(4) {
	case 0:
		return 0
	case 1:
		return []int{1, 10, maximum}[random.Intn(3)]
	default:
		return random.Intn(maximum + 1)
	}
}

func randomText(random *rand.Rand) string {
	const alphabet = "0123456789abcdefABCDEF:.:.[]%/ =\"\nxyz-"
	text := make([]byte, random.Intn(6))
	for index := range text {
		text[index] = alphabet[random.Intn(len(alphabet))]
	}
	return string(text)
}
