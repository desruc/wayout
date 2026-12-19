package store

import (
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestWriteRoutesKeepsOneRowPerContainerAndMinute(t *testing.T) {
	store := openStore(t, t.TempDir())
	minuteStart := time.Date(2026, 12, 19, 10, 4, 0, 0, time.UTC)
	proxyAddress := netip.MustParseAddrPort("172.18.0.5:8888")

	for _, routeSnapshots := range [][]RouteSnapshot{
		{
			{ContainerName: "app-1", Kind: "possible_proxy", ProxyAddress: proxyAddress},
			{ContainerName: "app-2", Kind: "shared_namespace", NamespaceContainerName: "app-1"},
			{ContainerName: "vpn-1", Kind: "vpn"},
		},
		{
			{ContainerName: "app-1", Kind: "proxy", ProxyAddress: proxyAddress},
		},
	} {
		if err := store.WriteRoutes(t.Context(), minuteStart, routeSnapshots); err != nil {
			t.Fatalf("WriteRoutes: %v", err)
		}
	}

	query := "SELECT concat_ws(' ', container.name, observed_at, kind, ifnull(namespace.name, 'null'), ifnull(proxy_address, 'null')) FROM route_snapshots JOIN containers AS container ON container.id = container_id LEFT JOIN containers AS namespace ON namespace.id = namespace_container_id ORDER BY container.name"
	want := []string{"app-1 1797674640 proxy null 172.18.0.5:8888", "app-2 1797674640 shared_namespace app-1 null", "vpn-1 1797674640 vpn null null"}
	if got := queryStrings(t, store, query); !slices.Equal(got, want) {
		t.Errorf("route snapshots = %v, want %v", got, want)
	}
}
