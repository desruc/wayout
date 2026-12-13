package logging_test

import (
	"bytes"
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

	"github.com/desruc/wayout/internal/logging"
)

func TestAddressesAreRedactedUnlessDebug(t *testing.T) {
	levels := []struct {
		configuredLevel  slog.Level
		wantAddressShown bool
	}{
		{slog.LevelInfo, false},
		{slog.LevelDebug, true},
	}

	for _, level := range levels {
		t.Run(level.configuredLevel.String(), func(t *testing.T) {
			addressShownAsWanted := func(call logCall) bool {
				var output bytes.Buffer
				call.logTo(logging.New(&output, level.configuredLevel))
				return call.addressShownIn(output.String()) == level.wantAddressShown
			}
			if err := quick.Check(addressShownAsWanted, &quick.Config{MaxCount: 2000}); err != nil {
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
			want: `msg="probe failed" err="dial tcp <redacted>:443: i/o timeout"`,
		},
		{
			name: "IPv6 endpoint keeps its brackets",
			log:  func(logger *slog.Logger) { logger.Info("connect [2001:db8::1]:51413") },
			want: `msg="connect [<redacted>]:51413"`,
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
	placement      placement
}

type placement struct {
	name string
	log  func(logger *slog.Logger, address netip.Addr, surroundedText string)
}

var placements = []placement{
	{"message", func(logger *slog.Logger, _ netip.Addr, text string) { logger.Info(text) }},
	{"key", func(logger *slog.Logger, _ netip.Addr, text string) { logger.Info("message", text, "value") }},
	{"string value", func(logger *slog.Logger, _ netip.Addr, text string) { logger.Info("message", "key", text) }},
	{"netip.AddrPort value", func(logger *slog.Logger, address netip.Addr, _ string) {
		logger.Info("message", "key", netip.AddrPortFrom(address, 443))
	}},
	{"net.IP value", func(logger *slog.Logger, address netip.Addr, _ string) {
		logger.Info("message", "key", net.IP(address.AsSlice()))
	}},
	{"error value", func(logger *slog.Logger, _ netip.Addr, text string) { logger.Info("message", "err", errors.New(text)) }},
	{"byte slice value", func(logger *slog.Logger, _ netip.Addr, text string) { logger.Info("message", "key", []byte(text)) }},
}

func (call logCall) logTo(logger *slog.Logger) {
	call.placement.log(logger, call.address, call.surroundedText)
}

func (call logCall) addressShownIn(output string) bool {
	return strings.Contains(output, call.address.String()) ||
		strings.Contains(output, net.IP(call.address.AsSlice()).String())
}

func (call logCall) GoString() string {
	return fmt.Sprintf("%s, address %s in %q", call.placement.name, call.address, call.surroundedText)
}

func (logCall) Generate(random *rand.Rand, _ int) reflect.Value {
	address := randomAddress(random)
	return reflect.ValueOf(logCall{
		address:        address,
		surroundedText: randomText(random) + address.String() + randomText(random),
		placement:      placements[random.Intn(len(placements))],
	})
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
