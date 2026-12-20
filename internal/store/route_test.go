package store

import (
	"net/netip"
	"slices"
	"testing"
	"time"
)

func TestWriteMinuteKeepsTheFirstRouteWrittenForEachContainerAndMinute(t *testing.T) {
	store := openStore(t, t.TempDir())
	minuteStart := time.Date(2026, 12, 19, 10, 4, 0, 0, time.UTC)
	proxyAddress := netip.MustParseAddrPort("172.18.0.5:8888")

	for _, routeSnapshots := range [][]RouteSnapshot{
		{
			{ContainerName: "app-1", Kind: "possible_proxy", ProxyAddress: proxyAddress, ProxyContainerName: "vpn-1"},
			{ContainerName: "app-2", Kind: "shared_namespace", NamespaceContainerName: "app-1"},
			{ContainerName: "vpn-1", Kind: "vpn"},
		},
		{
			{ContainerName: "app-1", Kind: "proxy", ProxyAddress: proxyAddress, ProxyContainerName: "vpn-2", ProxyVerdict: "proxy_check_failed"},
		},
	} {
		if err := store.WriteMinute(t.Context(), Minute{Start: minuteStart, Routes: routeSnapshots}); err != nil {
			t.Fatalf("WriteMinute: %v", err)
		}
	}

	query := "SELECT concat_ws(' ', container.name, observed_at, kind, ifnull(namespace.name, 'null'), ifnull(proxy_address, 'null'), ifnull(proxy.name, 'null'), ifnull(proxy_verdict, 'null')) FROM route_snapshots JOIN containers AS container ON container.id = container_id LEFT JOIN containers AS namespace ON namespace.id = namespace_container_id LEFT JOIN containers AS proxy ON proxy.id = proxy_container_id ORDER BY container.name"
	want := []string{"app-1 1797674640 possible_proxy null 172.18.0.5:8888 vpn-1 null", "app-2 1797674640 shared_namespace app-1 null null null", "vpn-1 1797674640 vpn null null null null"}
	if got := queryStrings(t, store, query); !slices.Equal(got, want) {
		t.Errorf("route snapshots = %v, want %v", got, want)
	}
}

func TestLatestRoutesGiveEachContainersLastRouteInTheRange(t *testing.T) {
	store := openStore(t, t.TempDir())
	firstMinute := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	proxyAddress := netip.MustParseAddrPort("172.18.0.5:8888")
	for minuteIndex, routeSnapshots := range [][]RouteSnapshot{
		{{ContainerName: "app-1", Kind: "direct"}, {ContainerName: "vpn-1", Kind: "vpn"}},
		{{ContainerName: "app-1", Kind: "proxy", ProxyAddress: proxyAddress, ProxyContainerName: "vpn-1", ProxyVerdict: "proxy"}},
		{{ContainerName: "app-1", Kind: "direct"}, {ContainerName: "app-2", Kind: "shared_namespace", NamespaceContainerName: "app-1"}},
	} {
		if err := store.WriteMinute(t.Context(), Minute{Start: firstMinute.Add(time.Duration(minuteIndex) * time.Minute), Routes: routeSnapshots}); err != nil {
			t.Fatalf("WriteMinute: %v", err)
		}
	}

	latestRoutes, err := store.LatestRoutes(t.Context(), firstMinute, firstMinute.Add(2*time.Minute))
	if err != nil {
		t.Fatalf("LatestRoutes: %v", err)
	}
	currentRoutes, err := store.CurrentRoutes(t.Context())
	if err != nil {
		t.Fatalf("CurrentRoutes: %v", err)
	}

	wantLatestRoutes := []ObservedRoute{
		{ObservedAt: firstMinute.Add(time.Minute), RouteSnapshot: RouteSnapshot{ContainerName: "app-1", Kind: "proxy", ProxyAddress: proxyAddress, ProxyContainerName: "vpn-1", ProxyVerdict: "proxy"}},
		{ObservedAt: firstMinute, RouteSnapshot: RouteSnapshot{ContainerName: "vpn-1", Kind: "vpn"}},
	}
	if !slices.Equal(latestRoutes, wantLatestRoutes) {
		t.Errorf("LatestRoutes =\n%+v\nwant\n%+v", latestRoutes, wantLatestRoutes)
	}
	wantCurrentRoutes := []ObservedRoute{
		{ObservedAt: firstMinute.Add(2 * time.Minute), RouteSnapshot: RouteSnapshot{ContainerName: "app-1", Kind: "direct"}},
		{ObservedAt: firstMinute.Add(2 * time.Minute), RouteSnapshot: RouteSnapshot{ContainerName: "app-2", Kind: "shared_namespace", NamespaceContainerName: "app-1"}},
	}
	if !slices.Equal(currentRoutes, wantCurrentRoutes) {
		t.Errorf("CurrentRoutes =\n%+v\nwant\n%+v", currentRoutes, wantCurrentRoutes)
	}
}
