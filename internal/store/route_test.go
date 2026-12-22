package store

import (
	"net/netip"
	"slices"
	"testing"
	"time"

	"github.com/desruc/wayout/internal/conntrack"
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

func TestRememberedProxiesAreConfirmedOnesUsedInTheLastDay(t *testing.T) {
	lastUse := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	proxyAddress := netip.MustParseAddrPort("172.18.0.5:8888")
	confirmed := RouteSnapshot{Kind: "proxy", ProxyAddress: proxyAddress, ProxyContainerName: "vpn-1", ProxyVerdict: "proxy"}
	remembered := RouteSnapshot{Kind: "proxy", ProxyAddress: proxyAddress, ProxyContainerName: "vpn-1"}
	checkFailed := RouteSnapshot{Kind: "proxy", ProxyAddress: proxyAddress, ProxyContainerName: "vpn-1", ProxyVerdict: "proxy_check_failed"}
	possible := RouteSnapshot{Kind: "possible_proxy", ProxyAddress: proxyAddress, ProxyContainerName: "vpn-1"}

	type recordedMinute struct {
		afterLastUse time.Duration
		route        RouteSnapshot
		usedProxy    bool
	}
	tests := []struct {
		name    string
		minutes []recordedMinute
		asOf    time.Duration
		want    bool
	}{
		{"used a day ago", []recordedMinute{{0, confirmed, true}}, 24 * time.Hour, true},
		{"used over a day ago, and remembered since", []recordedMinute{{0, confirmed, true}, {time.Hour, remembered, false}, {24 * time.Hour, remembered, false}}, 24*time.Hour + time.Minute, false},
		{"confirmed the minute after its use", []recordedMinute{{0, possible, true}, {time.Minute, confirmed, false}}, time.Hour, true},
		{"never confirmed", []recordedMinute{{0, possible, true}, {time.Minute, checkFailed, true}}, time.Hour, false},
		{"last used when a probe said it wasn't a proxy", []recordedMinute{{0, confirmed, true}, {time.Minute, RouteSnapshot{Kind: "direct"}, true}}, time.Hour, false},
		{"confirmed after a last use stored as direct", []recordedMinute{{0, RouteSnapshot{Kind: "direct"}, true}, {2 * time.Minute, confirmed, false}, {14 * time.Minute, confirmed, false}}, time.Hour, true},
		{"recorded as direct while idle, before proxies were remembered", []recordedMinute{{0, confirmed, true}, {time.Hour, RouteSnapshot{Kind: "direct"}, false}}, 2 * time.Hour, true},
		{"shared a VPN's network since", []recordedMinute{{0, confirmed, true}, {time.Hour, RouteSnapshot{Kind: "shared_namespace", NamespaceContainerName: "vpn-1"}, false}, {2 * time.Hour, RouteSnapshot{Kind: "direct"}, false}}, 3 * time.Hour, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := openStore(t, t.TempDir())
			for _, recorded := range test.minutes {
				recorded.route.ContainerName = "app-1"
				minute := Minute{Start: lastUse.Add(recorded.afterLastUse), Routes: []RouteSnapshot{recorded.route}}
				if recorded.usedProxy {
					minute.Destinations = []Destination{{ContainerName: "app-1", Protocol: conntrack.ProtocolTCP, Address: proxyAddress, ConnectionCount: 1}}
				}
				if err := store.WriteMinute(t.Context(), minute); err != nil {
					t.Fatalf("WriteMinute: %v", err)
				}
			}

			got, err := store.RememberedProxies(t.Context(), lastUse.Add(test.asOf))
			if err != nil {
				t.Fatalf("RememberedProxies: %v", err)
			}

			var want []RememberedProxy
			if test.want {
				want = []RememberedProxy{{ClientContainerName: "app-1", ProxyContainerName: "vpn-1", ProxyAddress: proxyAddress}}
			}
			if !slices.Equal(got, want) {
				t.Errorf("RememberedProxies = %+v, want %+v", got, want)
			}
		})
	}
}
