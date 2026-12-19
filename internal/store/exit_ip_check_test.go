package store

import (
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestLatestExitIPChecksGivesTheLatestCheckOfEachRoute(t *testing.T) {
	store := openStore(t, t.TempDir())
	firstCheck := time.Date(2026, 12, 19, 10, 4, 0, 0, time.UTC)
	proxyA := netip.MustParseAddrPort("172.18.0.5:8888")
	proxyB := netip.MustParseAddrPort("172.18.0.6:1080")
	directIP := netip.MustParseAddr("198.51.100.1")
	tunnelIP := netip.MustParseAddr("203.0.113.7")

	for _, check := range []ExitIPCheck{
		{CheckedAt: firstCheck, ExitAddress: directIP},
		{CheckedAt: firstCheck.Add(time.Minute), ProxyAddress: proxyA, ExitAddress: tunnelIP},
		{CheckedAt: firstCheck.Add(2 * time.Minute), ProxyAddress: proxyB, ExitAddress: tunnelIP},
		{CheckedAt: firstCheck.Add(10 * time.Minute), ProxyAddress: proxyA},
	} {
		if err := store.WriteExitIPCheck(t.Context(), check); err != nil {
			t.Fatalf("WriteExitIPCheck: %v", err)
		}
	}

	checks, err := store.LatestExitIPChecks(t.Context())
	if err != nil {
		t.Fatalf("LatestExitIPChecks: %v", err)
	}
	want := []ExitIPCheck{
		{CheckedAt: firstCheck, ExitAddress: directIP},
		{CheckedAt: firstCheck.Add(10 * time.Minute), ProxyAddress: proxyA},
		{CheckedAt: firstCheck.Add(2 * time.Minute), ProxyAddress: proxyB, ExitAddress: tunnelIP},
	}
	if !slices.Equal(checks, want) {
		t.Errorf("LatestExitIPChecks = %+v, want %+v", checks, want)
	}
}
