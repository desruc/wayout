package netdev

import (
	"reflect"
	"strings"
	"testing"
)

const procNetDevHeader = `Inter-|   Receive                                                |  Transmit
 face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed
`

func TestParse(t *testing.T) {
	content := procNetDevHeader +
		`    lo:   81808     878    0    0    0     0          0         0    81808     878    0    0    0     0       0          0
 tunl0:       0       0    0    0    0     0          0         0        0       0    0    0    0     0       0          0
  eth0: 375479098  296026    0    0    0     0          0         0 47117714  264766    0    0    0     0       0          0
   wg0: 18446744073709551615 9123456789    3    1    0     0          0         0 98765432109 87654321    0    2    0     0       0          0
verylongname123:       1       2    0    0    0     0          0         0        3       4    0    0    0     0       0          0
`

	interfaces, err := Parse(strings.NewReader(content))
	if err != nil {
		t.Fatalf("Parse: %v", err)
	}

	want := []Interface{
		{Name: "lo", ReceivedBytes: 81808, ReceivedPackets: 878, TransmittedBytes: 81808, TransmittedPackets: 878},
		{Name: "tunl0"},
		{Name: "eth0", ReceivedBytes: 375479098, ReceivedPackets: 296026, TransmittedBytes: 47117714, TransmittedPackets: 264766},
		{Name: "wg0", ReceivedBytes: 18446744073709551615, ReceivedPackets: 9123456789, TransmittedBytes: 98765432109, TransmittedPackets: 87654321},
		{Name: "verylongname123", ReceivedBytes: 1, ReceivedPackets: 2, TransmittedBytes: 3, TransmittedPackets: 4},
	}
	if !reflect.DeepEqual(interfaces, want) {
		t.Errorf("Parse =\n%+v\nwant\n%+v", interfaces, want)
	}
}

func TestParseRejectsMalformedContent(t *testing.T) {
	tests := []struct {
		name      string
		content   string
		wantError string
	}{
		{"empty", "", "missing the /proc/net/dev header"},
		{"other file", "ipv4     2 tcp      6 431999 ESTABLISHED\n", "want the /proc/net/dev header"},
		{"no colon", procNetDevHeader + "  eth0 1 2 0 0 0 0 0 0 3 4 0 0 0 0 0 0\n", "line 3: want an interface name followed by a colon"},
		{"too few counters", procNetDevHeader + "  eth0: 1 2 0 0 0 0 0 0 3 4 0 0 0 0 0\n", "line 3: interface eth0: want 16 counters, got 15"},
		{"counter overflows", procNetDevHeader + "  eth0: 18446744073709551616 2 0 0 0 0 0 0 3 4 0 0 0 0 0 0\n", `line 3: interface eth0: counter 1 is "18446744073709551616"`},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := Parse(strings.NewReader(test.content))
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Errorf("Parse error = %v, want it to contain %q", err, test.wantError)
			}
		})
	}
}

func TestIsTunnel(t *testing.T) {
	tests := []struct {
		interfaceName string
		want          bool
	}{
		{"tun0", true},
		{"tun-vpn", true},
		{"wg0", true},
		{"wg-vpn", true},
		{"tunl0", false},
		{"eth0", false},
		{"lo", false},
	}

	for _, test := range tests {
		if got := (Interface{Name: test.interfaceName}).IsTunnel(); got != test.want {
			t.Errorf("Interface{Name: %q}.IsTunnel() = %v, want %v", test.interfaceName, got, test.want)
		}
	}
}
