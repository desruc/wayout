package conntrack

import (
	"net/netip"
	"reflect"
	"strings"
	"testing"
)

var parseTests = []struct {
	name     string
	contents string
	want     Table
}{
	{
		name:     "tcp with state and assured flag",
		contents: "ipv4     2 tcp      6 73 TIME_WAIT src=203.0.113.24 dst=192.168.1.20 sport=51138 dport=8443 src=192.168.1.20 dst=203.0.113.24 sport=8443 dport=51138 [ASSURED] mark=0 zone=0 use=2\n",
		want: Table{Entries: []Entry{{
			Protocol: ProtocolTCP,
			TCPState: TCPStateTimeWait,
			Original: Tuple{Source: netip.MustParseAddrPort("203.0.113.24:51138"), Destination: netip.MustParseAddrPort("192.168.1.20:8443")},
			Reply:    Tuple{Source: netip.MustParseAddrPort("192.168.1.20:8443"), Destination: netip.MustParseAddrPort("203.0.113.24:51138")},
			Assured:  true,
		}}},
	},
	{
		name:     "udp without state",
		contents: "ipv4     2 udp      17 27 src=192.168.1.20 dst=192.168.1.1 sport=35327 dport=53 src=192.168.1.1 dst=192.168.1.20 sport=53 dport=35327 mark=0 zone=0 use=2\n",
		want: Table{Entries: []Entry{{
			Protocol: ProtocolUDP,
			Original: Tuple{Source: netip.MustParseAddrPort("192.168.1.20:35327"), Destination: netip.MustParseAddrPort("192.168.1.1:53")},
			Reply:    Tuple{Source: netip.MustParseAddrPort("192.168.1.1:53"), Destination: netip.MustParseAddrPort("192.168.1.20:35327")},
		}}},
	},
	{
		name:     "icmp unreplied",
		contents: "ipv4     2 icmp     1 29 src=172.17.0.5 dst=198.51.100.7 type=8 code=0 id=17 [UNREPLIED] src=198.51.100.7 dst=192.168.1.20 type=0 code=0 id=17 mark=0 zone=0 use=2\n",
		want: Table{Entries: []Entry{{
			Protocol:  ProtocolICMP,
			Original:  Tuple{Source: netip.MustParseAddrPort("172.17.0.5:0"), Destination: netip.MustParseAddrPort("198.51.100.7:0"), ICMP: ICMP{Type: 8, ID: 17}},
			Reply:     Tuple{Source: netip.MustParseAddrPort("198.51.100.7:0"), Destination: netip.MustParseAddrPort("192.168.1.20:0"), ICMP: ICMP{Type: 0, ID: 17}},
			Unreplied: true,
		}}},
	},
	{
		name:     "tcp with byte counts",
		contents: "ipv4     2 tcp      6 431999 ESTABLISHED src=172.17.0.5 dst=198.51.100.7 sport=40312 dport=443 packets=12 bytes=2048 src=198.51.100.7 dst=192.168.1.20 sport=443 dport=40312 packets=10 bytes=8192 [ASSURED] mark=0 zone=0 use=2\n",
		want: Table{Entries: []Entry{{
			Protocol: ProtocolTCP,
			TCPState: TCPStateEstablished,
			Original: Tuple{Source: netip.MustParseAddrPort("172.17.0.5:40312"), Destination: netip.MustParseAddrPort("198.51.100.7:443")},
			Reply:    Tuple{Source: netip.MustParseAddrPort("198.51.100.7:443"), Destination: netip.MustParseAddrPort("192.168.1.20:40312")},
			Assured:  true,
			Bytes:    &ByteCounts{Original: 2048, Reply: 8192},
		}}},
	},
	{
		name:     "udp unreplied with byte counts",
		contents: "ipv4     2 udp      17 29 src=172.17.0.5 dst=192.0.2.53 sport=41000 dport=40000 packets=1 bytes=300 [UNREPLIED] src=192.0.2.53 dst=192.168.1.20 sport=40000 dport=41000 packets=0 bytes=0 mark=0 zone=0 use=2\n",
		want: Table{Entries: []Entry{{
			Protocol:  ProtocolUDP,
			Original:  Tuple{Source: netip.MustParseAddrPort("172.17.0.5:41000"), Destination: netip.MustParseAddrPort("192.0.2.53:40000")},
			Reply:     Tuple{Source: netip.MustParseAddrPort("192.0.2.53:40000"), Destination: netip.MustParseAddrPort("192.168.1.20:41000")},
			Unreplied: true,
			Bytes:     &ByteCounts{Original: 300, Reply: 0},
		}}},
	},
	{
		name:     "offloaded tcp without expiry or state",
		contents: "ipv4     2 tcp      6 src=172.17.0.5 dst=198.51.100.7 sport=40312 dport=443 src=198.51.100.7 dst=192.168.1.20 sport=443 dport=40312 [OFFLOAD] mark=0 zone=0 use=3\n",
		want: Table{Entries: []Entry{{
			Protocol: ProtocolTCP,
			Original: Tuple{Source: netip.MustParseAddrPort("172.17.0.5:40312"), Destination: netip.MustParseAddrPort("198.51.100.7:443")},
			Reply:    Tuple{Source: netip.MustParseAddrPort("198.51.100.7:443"), Destination: netip.MustParseAddrPort("192.168.1.20:40312")},
		}}},
	},
	{
		name:     "ipv6 is skipped",
		contents: "ipv6     10 tcp      6 300 ESTABLISHED src=2001:db8::5 dst=2001:db8::7 sport=40312 dport=443 src=2001:db8::7 dst=2001:db8::5 sport=443 dport=40312 [ASSURED] mark=0 zone=0 use=2\n",
		want:     Table{Skipped: 1},
	},
	{
		name:     "other ipv4 protocols are skipped",
		contents: "ipv4     2 gre      47 179 src=192.0.2.1 dst=192.0.2.2 srckey=0x0 dstkey=0x0 src=192.0.2.2 dst=192.0.2.1 srckey=0x0 dstkey=0x0 [ASSURED] mark=0 zone=0 use=2\nipv4     2 unknown  41 579 src=192.0.2.1 dst=192.0.2.2 src=192.0.2.2 dst=192.0.2.1 mark=0 zone=0 use=2\n",
		want:     Table{Skipped: 2},
	},
	{
		name: "malformed ipv4 lines are counted",
		contents: strings.Join([]string{
			"ipv4     2 tcp",
			"ipv4     2 tcp      17 73 TIME_WAIT src=192.0.2.1 dst=192.0.2.2 sport=1 dport=2 src=192.0.2.2 dst=192.0.2.1 sport=2 dport=1 use=2",
			"ipv4     2 tcp      6 73 WAITING src=192.0.2.1 dst=192.0.2.2 sport=1 dport=2 src=192.0.2.2 dst=192.0.2.1 sport=2 dport=1 use=2",
			"ipv4     2 udp      17 73 TIME_WAIT src=192.0.2.1 dst=192.0.2.2 sport=1 dport=2 src=192.0.2.2 dst=192.0.2.1 sport=2 dport=1 use=2",
			"ipv4     2 tcp      6 73 TIME_WAIT src=192.0.2.1 dst=192.0.2.2 sport=1 dport=2 use=2",
			"ipv4     2 tcp      6 73 TIME_WAIT src=2001:db8::1 dst=192.0.2.2 sport=1 dport=2 src=192.0.2.2 dst=2001:db8::1 sport=2 dport=1 use=2",
			"ipv4     2 tcp      6 73 TIME_WAIT src=192.0.2.1 dst=192.0.2.2 sport=1 dport=70000 src=192.0.2.2 dst=192.0.2.1 sport=70000 dport=1 use=2",
			"ipv4     2 icmp     1 29 src=192.0.2.1 dst=192.0.2.2 type=8 code=0 src=192.0.2.2 dst=192.0.2.1 type=0 code=0 use=2",
			"ipv4     2 udp      17 29 src=192.0.2.1 dst=192.0.2.2 sport=1 dport=2 bytes=100 src=192.0.2.2 dst=192.0.2.1 sport=2 dport=1 use=2",
		}, "\n"),
		want: Table{Malformed: 9},
	},
	{
		name: "every line is an entry, skipped or malformed",
		contents: "ipv4     2 udp      17 27 src=192.168.1.20 dst=192.168.1.1 sport=35327 dport=53 src=192.168.1.1 dst=192.168.1.20 sport=53 dport=35327 mark=0 zone=0 use=2\n" +
			"ipv6     10 udp      17 27 src=2001:db8::5 dst=2001:db8::1 sport=35327 dport=53 src=2001:db8::1 dst=2001:db8::5 sport=53 dport=35327 mark=0 zone=0 use=2\n" +
			"\n" +
			"ipv4     2 udp      17 27 src=192.168.1.20\n",
		want: Table{
			Entries: []Entry{{
				Protocol: ProtocolUDP,
				Original: Tuple{Source: netip.MustParseAddrPort("192.168.1.20:35327"), Destination: netip.MustParseAddrPort("192.168.1.1:53")},
				Reply:    Tuple{Source: netip.MustParseAddrPort("192.168.1.1:53"), Destination: netip.MustParseAddrPort("192.168.1.20:35327")},
			}},
			Skipped:   1,
			Malformed: 1,
		},
	},
}

func TestParse(t *testing.T) {
	for _, test := range parseTests {
		t.Run(test.name, func(t *testing.T) {
			table := Parse([]byte(test.contents))
			if !reflect.DeepEqual(table, test.want) {
				t.Errorf("Parse =\n%+v\nwant\n%+v", table, test.want)
			}
		})
	}
}

func FuzzParse(f *testing.F) {
	for _, test := range parseTests {
		f.Add([]byte(test.contents))
	}

	f.Fuzz(func(t *testing.T, contents []byte) {
		table := Parse(contents)

		nonBlankLineCount := 0
		for line := range strings.Lines(string(contents)) {
			if len(strings.Fields(line)) > 0 {
				nonBlankLineCount++
			}
		}
		if countedLineCount := len(table.Entries) + table.Skipped + table.Malformed; countedLineCount != nonBlankLineCount {
			t.Errorf("entries + skipped + malformed = %d, want %d non-blank lines", countedLineCount, nonBlankLineCount)
		}

		for _, entry := range table.Entries {
			for _, endpoint := range []netip.AddrPort{entry.Original.Source, entry.Original.Destination, entry.Reply.Source, entry.Reply.Destination} {
				if !endpoint.Addr().Is4() {
					t.Errorf("entry %+v has non-IPv4 endpoint %v", entry, endpoint)
				}
				if entry.Protocol == ProtocolICMP && endpoint.Port() != 0 {
					t.Errorf("icmp entry %+v has a port", entry)
				}
			}
			if entry.Protocol != ProtocolTCP && entry.TCPState != "" {
				t.Errorf("%s entry %+v has a TCP state", entry.Protocol, entry)
			}
			if entry.Protocol != ProtocolICMP && (entry.Original.ICMP != ICMP{} || entry.Reply.ICMP != ICMP{}) {
				t.Errorf("%s entry %+v has ICMP fields", entry.Protocol, entry)
			}
		}
	})
}
