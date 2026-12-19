package ipclass

import (
	"net/netip"
	"testing"
)

func TestIsPublic(t *testing.T) {
	tests := []struct {
		address netip.Addr
		want    bool
	}{
		{netip.MustParseAddr("198.51.100.7"), true},
		{netip.MustParseAddr("2001:db8::1"), true},
		{netip.MustParseAddr("10.77.192.23"), false},
		{netip.MustParseAddr("100.64.0.1"), false},
		{netip.MustParseAddr("127.0.0.1"), false},
		{netip.MustParseAddr("172.18.0.3"), false},
		{netip.MustParseAddr("192.168.1.1"), false},
		{netip.MustParseAddr("224.0.0.251"), false},
		{netip.MustParseAddr("255.255.255.255"), false},
		{netip.MustParseAddr("::ffff:10.0.0.1"), false},
		{netip.Addr{}, false},
	}
	for _, test := range tests {
		if got := IsPublic(test.address); got != test.want {
			t.Errorf("IsPublic(%v) = %v, want %v", test.address, got, test.want)
		}
	}
}
