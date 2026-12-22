package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/desruc/wayout/internal/aggregate"
	"github.com/desruc/wayout/internal/attribution"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/namer"
	"github.com/desruc/wayout/internal/probe"
	"github.com/desruc/wayout/internal/routes"
	"github.com/desruc/wayout/internal/snapshot/snapshottest"
	"github.com/desruc/wayout/internal/store"
)

const (
	fixtureFolder            = "../../testdata/snapshots/server-1"
	fixtureNetworkOwnersPath = "../../testdata/dbip-asn-lite.csv"
)

var (
	fixtureNow          = time.Date(2026, 12, 19, 10, 30, 20, 0, time.UTC)
	fixtureLastMinute   = time.Date(2026, 12, 19, 10, 29, 0, 0, time.UTC)
	fixtureProxyAddress = netip.MustParseAddrPort("172.18.0.3:1050")
)

func TestContainersShowEachContainersRouteBypassesAndTopDestinations(t *testing.T) {
	database := fixtureStore(t, nil)
	bypassMinute := store.Minute{Start: fixtureNow.Truncate(time.Minute).Add(-time.Minute), Destinations: []store.Destination{
		{ContainerName: "app-6", Protocol: conntrack.ProtocolTCP, Address: netip.MustParseAddrPort("198.51.100.50:443"), ConnectionCount: 1},
	}}
	if err := database.WriteMinute(t.Context(), bypassMinute); err != nil {
		t.Fatal(err)
	}

	var got containerRows
	body := getJSON(t, database, true, "/api/containers", &got)

	if strings.Contains(body, aggregate.HostContainerName) {
		t.Errorf("body = %s, want the host only under \"host\", never as a container named %s", body, aggregate.HostContainerName)
	}
	if wantTo := time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC); !got.To.Equal(wantTo) || !got.From.Equal(wantTo.Add(-24*time.Hour)) {
		t.Errorf("range = %v to %v, want the 24 hours to %v", got.From, got.To, wantTo)
	}
	if len(got.Host.TopDestinations) != topDestinationsPerRow {
		t.Errorf("host top destinations = %+v, want %d", got.Host.TopDestinations, topDestinationsPerRow)
	}
	if len(got.Containers) != 19 {
		t.Errorf("%d container rows, want one for each of the fixture's 19 running containers", len(got.Containers))
	}
	rowsByName := map[string]containerRow{}
	for _, row := range got.Containers {
		rowsByName[row.Name] = row
	}
	wantProxyRoute := containerRoute{Kind: "possible_proxy", Proxy: &routeProxy{Container: "vpn-1", Endpoint: fixtureProxyAddress, LastUsedAt: fixtureLastMinute}}
	for _, name := range []string{"app-6", "app-14", "app-18"} {
		if route := rowsByName[name].Route; !reflect.DeepEqual(route, wantProxyRoute) {
			t.Errorf("%s route = %+v, want %+v", name, route, wantProxyRoute)
		}
	}
	for _, name := range []string{"app-1", "app-4", "app-5"} {
		if route := rowsByName[name].Route; !reflect.DeepEqual(route, containerRoute{Kind: "host_network"}) {
			t.Errorf("%s route = %+v, want host_network, since its connections are listed under the host", name, route)
		}
	}
	for name, row := range rowsByName {
		wantBypassDestinations := 0
		if name == "app-6" {
			wantBypassDestinations = 1
		}
		if row.BypassDestinations != wantBypassDestinations {
			t.Errorf("%s bypass destinations = %d, want %d", name, row.BypassDestinations, wantBypassDestinations)
		}
	}
	wantAppDestinations := []destination{
		{Protocol: conntrack.ProtocolTCP, Destination: fixtureProxyAddress, ConnectionMinutes: 4},
		{Protocol: conntrack.ProtocolTCP, Destination: netip.MustParseAddrPort("198.51.100.50:443"), NetworkOwner: &networkOwner{ASNumber: 64497, Name: "owner-5"}, ConnectionMinutes: 1},
	}
	if got := rowsByName["app-6"].TopDestinations; !reflect.DeepEqual(got, wantAppDestinations) {
		t.Errorf("app-6 top destinations = %+v, want %+v", got, wantAppDestinations)
	}
}

func TestSummaryShowsEachExitWithItsStatus(t *testing.T) {
	verifiedProxy := map[netip.AddrPort]probe.Result{fixtureProxyAddress: {Verdict: probe.VerdictProxy, Protocol: probe.ProtocolHTTP}}
	directExitIP, vpnExitIP := netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("198.51.100.4")
	directCheck := store.ExitIPCheck{CheckedAt: fixtureNow.Add(-20 * time.Minute), ExitAddress: directExitIP}
	proxyCheck := store.ExitIPCheck{CheckedAt: fixtureNow.Add(-5 * time.Minute), ProxyAddress: fixtureProxyAddress, ExitAddress: vpnExitIP}
	failedProxyCheck := store.ExitIPCheck{CheckedAt: fixtureNow.Add(-time.Minute), ProxyAddress: fixtureProxyAddress}
	proxies := []summaryProxy{{Endpoint: fixtureProxyAddress, Verdict: "proxy", LastUsedAt: fixtureLastMinute}}

	tests := []struct {
		name         string
		probeResults map[netip.AddrPort]probe.Result
		exitIPCheck  bool
		checks       []store.ExitIPCheck
		want         []summaryRoute
	}{
		{
			name:        "a VPN without a verified proxy isn't checked",
			exitIPCheck: true,
			checks:      []store.ExitIPCheck{directCheck},
			want: []summaryRoute{
				{Kind: "direct", Status: exitIPChecked, ExitIP: directExitIP, CheckedAt: directCheck.CheckedAt},
				{Kind: "vpn", Container: "vpn-1", Proxies: []summaryProxy{{Endpoint: fixtureProxyAddress, Verdict: "not_verified", LastUsedAt: fixtureLastMinute}}, Status: exitIPNotChecked},
			},
		},
		{
			name:         "a VPN whose proxy needs a password isn't checked",
			probeResults: map[netip.AddrPort]probe.Result{fixtureProxyAddress: {Verdict: probe.VerdictProxyNeedsPassword, Protocol: probe.ProtocolSOCKS5}},
			exitIPCheck:  true,
			checks:       []store.ExitIPCheck{directCheck},
			want: []summaryRoute{
				{Kind: "direct", Status: exitIPChecked, ExitIP: directExitIP, CheckedAt: directCheck.CheckedAt},
				{Kind: "vpn", Container: "vpn-1", Proxies: []summaryProxy{{Endpoint: fixtureProxyAddress, Verdict: "proxy_needs_password", LastUsedAt: fixtureLastMinute}}, Status: exitIPNotChecked},
			},
		},
		{
			name:         "routes wait for their first check",
			probeResults: verifiedProxy,
			exitIPCheck:  true,
			want: []summaryRoute{
				{Kind: "direct", Status: exitIPPending},
				{Kind: "vpn", Container: "vpn-1", Proxies: proxies, Status: exitIPPending},
			},
		},
		{
			name:         "a VPN shows the exit IP its proxy's check found",
			probeResults: verifiedProxy,
			exitIPCheck:  true,
			checks:       []store.ExitIPCheck{directCheck, proxyCheck},
			want: []summaryRoute{
				{Kind: "direct", Status: exitIPChecked, ExitIP: directExitIP, CheckedAt: directCheck.CheckedAt},
				{Kind: "vpn", Container: "vpn-1", Proxies: proxies, Status: exitIPChecked, ExitIP: vpnExitIP, CheckedAt: proxyCheck.CheckedAt},
			},
		},
		{
			name:         "the latest check failed",
			probeResults: verifiedProxy,
			exitIPCheck:  true,
			checks:       []store.ExitIPCheck{directCheck, proxyCheck, failedProxyCheck},
			want: []summaryRoute{
				{Kind: "direct", Status: exitIPChecked, ExitIP: directExitIP, CheckedAt: directCheck.CheckedAt},
				{Kind: "vpn", Container: "vpn-1", Proxies: proxies, Status: exitIPFailed, CheckedAt: failedProxyCheck.CheckedAt},
			},
		},
		{
			name:         "checks are off",
			probeResults: verifiedProxy,
			checks:       []store.ExitIPCheck{directCheck, proxyCheck},
			want: []summaryRoute{
				{Kind: "direct", Status: exitIPChecksOff},
				{Kind: "vpn", Container: "vpn-1", Proxies: proxies, Status: exitIPChecksOff},
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			database := fixtureStore(t, test.probeResults)
			for _, check := range test.checks {
				if err := database.WriteExitIPCheck(t.Context(), check); err != nil {
					t.Fatal(err)
				}
			}

			var got summary
			getJSON(t, database, test.exitIPCheck, "/api/summary", &got)

			if !reflect.DeepEqual(got.Routes, test.want) {
				t.Errorf("routes =\n%+v\nwant\n%+v", got.Routes, test.want)
			}
			if wantUpdatedAt := time.Date(2026, 12, 19, 10, 29, 0, 0, time.UTC); !got.UpdatedAt.Equal(wantUpdatedAt) {
				t.Errorf("updated at = %v, want the last recorded minute, %v", got.UpdatedAt, wantUpdatedAt)
			}
			if got.DatabaseBytes <= 0 {
				t.Errorf("database bytes = %d, want the database's size", got.DatabaseBytes)
			}
		})
	}
}

func TestEndpointsAgreeOnAContainerThatLastUsedItsProxyHoursAgo(t *testing.T) {
	database, err := store.Open(t.Context(), t.TempDir(), discardLogger)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })
	lastUse := fixtureLastMinute.Add(-5 * time.Hour)
	bypassAddress := netip.MustParseAddrPort("198.51.100.50:443")
	for _, minute := range []struct {
		start        time.Time
		proxyVerdict string
		destination  netip.AddrPort
	}{{lastUse, "proxy", fixtureProxyAddress}, {fixtureLastMinute, "", bypassAddress}} {
		if err := database.WriteMinute(t.Context(), store.Minute{
			Start: minute.start,
			Routes: []store.RouteSnapshot{
				{ContainerName: "app-1", Kind: "proxy", ProxyAddress: fixtureProxyAddress, ProxyContainerName: "vpn-1", ProxyVerdict: minute.proxyVerdict},
				{ContainerName: "app-2", Kind: "possible_proxy", ProxyAddress: fixtureProxyAddress, ProxyContainerName: "vpn-1"},
				{ContainerName: "vpn-1", Kind: "vpn"},
			},
			Destinations: []store.Destination{
				{ContainerName: "app-1", Protocol: conntrack.ProtocolTCP, Address: minute.destination, ConnectionCount: 1},
				{ContainerName: "app-2", Protocol: conntrack.ProtocolTCP, Address: fixtureProxyAddress, ConnectionCount: 1},
			},
		}); err != nil {
			t.Fatal(err)
		}
	}

	var gotContainers containerRows
	getJSON(t, database, true, "/api/containers?since=1h", &gotContainers)
	var gotFlows flows
	getJSON(t, database, true, "/api/flows?since=1h", &gotFlows)
	var gotSummary summary
	getJSON(t, database, true, "/api/summary", &gotSummary)

	wantRoute := containerRoute{Kind: "proxy", Proxy: &routeProxy{Container: "vpn-1", Endpoint: fixtureProxyAddress, LastUsedAt: lastUse}}
	if row := gotContainers.Containers[0]; !reflect.DeepEqual(row.Route, wantRoute) || row.BypassDestinations != 1 {
		t.Errorf("container row = %+v, want route %+v and 1 bypass", row, wantRoute)
	}
	if flow := gotFlows.Containers[0]; !reflect.DeepEqual(flow.Route, wantRoute) || len(flow.Destinations) != 1 || flow.Destinations[0].Destination != bypassAddress {
		t.Errorf("container flow = %+v, want route %+v and only %v, since it didn't use its proxy in the range", flow, wantRoute, bypassAddress)
	}
	wantProxies := []summaryProxy{{Endpoint: fixtureProxyAddress, Verdict: "proxy", LastUsedAt: fixtureLastMinute}}
	if got := gotSummary.Routes[1].Proxies; !reflect.DeepEqual(got, wantProxies) {
		t.Errorf("vpn-1's proxies = %+v, want %+v: app-1's confirmed proxy, last used by app-2, whose own probe hasn't answered", got, wantProxies)
	}
}

func TestEndpointsWithARangeAnswerForEachSince(t *testing.T) {
	database := fixtureStore(t, nil)
	wantTo := time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC)

	for _, path := range []string{"/api/containers", "/api/flows", "/api/containers/vpn-1/traffic"} {
		for since, wantLength := range map[string]time.Duration{"": 24 * time.Hour, "?since=1h": time.Hour, "?since=24h": 24 * time.Hour, "?since=7d": 7 * 24 * time.Hour, "?since=30d": 30 * 24 * time.Hour} {
			var got struct{ From, To time.Time }
			getJSON(t, database, true, path+since, &got)
			if !got.To.Equal(wantTo) || !got.From.Equal(wantTo.Add(-wantLength)) {
				t.Errorf("GET %s%s range = %v to %v, want the %v to %v", path, since, got.From, got.To, wantLength, wantTo)
			}
		}
		for _, since := range []string{"?since=2h", "?since=", "?since=24H", "?since=1h&since=24h"} {
			recorder := serve(t, database, true, path+since)
			if recorder.Code != http.StatusBadRequest || recorder.Body.String() != `{"error":"since must be 1h, 24h, 7d or 30d"}`+"\n" {
				t.Errorf("GET %s%s = %d %s, want 400 with a JSON error", path, since, recorder.Code, recorder.Body.String())
			}
		}
	}
}

func TestTrafficAddsUpEachBucketAndKeepsTheTunnelApart(t *testing.T) {
	database := fixtureStore(t, nil)
	lastMinute := fixtureNow.Truncate(time.Minute).Add(-time.Minute)
	for minuteIndex := range 3 {
		minute := store.Minute{Start: lastMinute.Add(time.Duration(-minuteIndex) * time.Minute), Traffic: []store.Traffic{
			{ContainerName: "vpn-1", ReceivedBytes: 1000, TransmittedBytes: 100, Tunnel: &store.TunnelTraffic{ReceivedBytes: 900, TransmittedBytes: 90}},
			{ContainerName: "app-2", ReceivedBytes: 10, TransmittedBytes: 1},
		}}
		if err := database.WriteMinute(t.Context(), minute); err != nil {
			t.Fatal(err)
		}
	}

	var vpnTraffic, appTraffic containerTraffic
	getJSON(t, database, true, "/api/containers/vpn-1/traffic", &vpnTraffic)
	getJSON(t, database, true, "/api/containers/app-2/traffic?since=1h", &appTraffic)

	if len(vpnTraffic.Buckets) != 96 || vpnTraffic.BucketSeconds != 900 {
		t.Fatalf("24 hours of traffic = %d buckets of %d seconds, want 96 of 900", len(vpnTraffic.Buckets), vpnTraffic.BucketSeconds)
	}
	received, transmitted := uint64(3000), uint64(300)
	wantLastBucket := trafficBucket{Start: time.Date(2026, 12, 19, 10, 15, 0, 0, time.UTC), ReceivedBytes: &received, TransmittedBytes: &transmitted, Tunnel: &tunnelBytes{ReceivedBytes: 2700, TransmittedBytes: 270}}
	if got := vpnTraffic.Buckets[95]; !reflect.DeepEqual(got, wantLastBucket) {
		t.Errorf("last bucket = %+v, want %+v", got, wantLastBucket)
	}
	if got := vpnTraffic.Buckets[94]; got.ReceivedBytes != nil || got.TransmittedBytes != nil || got.Tunnel != nil {
		t.Errorf("a bucket with no recorded minute = %+v, want null bytes and no tunnel", got)
	}
	if len(appTraffic.Buckets) != 60 || appTraffic.Buckets[59].Tunnel != nil || *appTraffic.Buckets[59].ReceivedBytes != 10 || *appTraffic.Buckets[57].ReceivedBytes != 10 {
		t.Errorf("app-2's hour = %+v, want 60 one-minute buckets with 10 bytes in each of the last three and no tunnel", appTraffic.Buckets)
	}

	for _, path := range []string{"/api/containers/(host)/traffic", "/api/containers/app-404/traffic"} {
		if recorder := serve(t, database, true, path); recorder.Code != http.StatusNotFound || !strings.Contains(recorder.Body.String(), `"error"`) {
			t.Errorf("GET %s = %d %s, want 404 with a JSON error", path, recorder.Code, recorder.Body.String())
		}
	}
}

func TestFlowsGoFromEachContainerThroughItsRouteToItsDestinations(t *testing.T) {
	database := fixtureStore(t, nil)
	busyMinute := store.Minute{Start: fixtureNow.Truncate(time.Minute).Add(-time.Minute)}
	for addressIndex := range flowDestinationsPerSource + 2 {
		address := netip.AddrPortFrom(netip.AddrFrom4([4]byte{198, 51, 100, byte(addressIndex + 1)}), 443)
		busyMinute.Destinations = append(busyMinute.Destinations,
			store.Destination{ContainerName: "app-2", Protocol: conntrack.ProtocolTCP, Address: address, ConnectionCount: 1},
			store.Destination{ContainerName: "app-6", Protocol: conntrack.ProtocolTCP, Address: address, ConnectionCount: 5},
		)
	}
	if err := database.WriteMinute(t.Context(), busyMinute); err != nil {
		t.Fatal(err)
	}

	var got flows
	body := getJSON(t, database, true, "/api/flows", &got)

	if strings.Contains(body, aggregate.HostContainerName) {
		t.Errorf("body = %s, want the host only under \"host\", never as a container named %s", body, aggregate.HostContainerName)
	}
	if len(got.Containers) != 19 {
		t.Errorf("%d container flows, want one for each of the fixture's 19 running containers", len(got.Containers))
	}
	if len(got.Host.Destinations) != 7 || got.Host.OtherDestinations != (otherDestinations{}) {
		t.Errorf("host = %+v, want the fixture's 7 public host destinations and no others", got.Host)
	}
	flowsByName := map[string]containerFlow{}
	for _, flow := range got.Containers {
		flowsByName[flow.Name] = flow
	}
	wantFlows := map[string]containerFlow{
		"vpn-1": {
			Name:         "vpn-1",
			Route:        containerRoute{Kind: "vpn"},
			Destinations: []destination{{Protocol: conntrack.ProtocolUDP, Destination: netip.MustParseAddrPort("192.0.2.0:1033"), NetworkOwner: &networkOwner{ASNumber: 64497, Name: "owner-2"}, ConnectionMinutes: 2}},
		},
		"app-1": {Name: "app-1", Route: containerRoute{Kind: "host_network"}, Destinations: []destination{}},
	}
	if busyFlow := flowsByName["app-2"]; len(busyFlow.Destinations) != flowDestinationsPerSource || busyFlow.OtherDestinations != (otherDestinations{Destinations: 2, ConnectionMinutes: 2}) {
		t.Errorf("app-2 flow = %+v, want its %d top destinations and the other 2 added up", busyFlow, flowDestinationsPerSource)
	}
	proxyFlow := flowsByName["app-6"]
	if len(proxyFlow.Destinations) != flowDestinationsPerSource+1 || proxyFlow.Destinations[flowDestinationsPerSource] != (destination{Protocol: conntrack.ProtocolTCP, Destination: fixtureProxyAddress, ConnectionMinutes: 4}) || proxyFlow.OtherDestinations != (otherDestinations{Destinations: 2, ConnectionMinutes: 10}) {
		t.Errorf("app-6 flow = %+v, want its %d top destinations, then its quieter proxy, and the other 2 added up", proxyFlow, flowDestinationsPerSource)
	}
	for name, want := range wantFlows {
		if got := flowsByName[name]; !reflect.DeepEqual(got, want) {
			t.Errorf("%s flow =\n%+v\nwant\n%+v", name, got, want)
		}
	}
}

func serve(t *testing.T, database *store.Store, exitIPCheck bool, path string) *httptest.ResponseRecorder {
	t.Helper()
	ownerFixture, err := os.Open(fixtureNetworkOwnersPath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = ownerFixture.Close() }()
	networkOwners, err := namer.ReadDBIP(ownerFixture)
	if err != nil {
		t.Fatalf("namer.ReadDBIP: %v", err)
	}
	recorder := httptest.NewRecorder()
	handler := newHandler(endpoints{store: database, networkOwners: networkOwners, exitIPCheck: exitIPCheck, now: func() time.Time { return fixtureNow }, logger: discardLogger})
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	return recorder
}

func getJSON(t *testing.T, database *store.Store, exitIPCheck bool, path string, response any) string {
	t.Helper()
	recorder := serve(t, database, exitIPCheck, path)

	if recorder.Code != http.StatusOK {
		t.Fatalf("GET %s = %d %s, want 200", path, recorder.Code, recorder.Body.String())
	}
	if err := json.Unmarshal(recorder.Body.Bytes(), response); err != nil {
		t.Fatalf("decode %s: %v", recorder.Body.String(), err)
	}
	return recorder.Body.String()
}

func fixtureStore(t *testing.T, probeResults map[netip.AddrPort]probe.Result) *store.Store {
	t.Helper()
	procRoot := filepath.Join(fixtureFolder, "proc")
	fixtureInventory, err := inventory.Read(t.Context(), docker.NewClient(snapshottest.ServeDocker(t, fixtureFolder)), procRoot, discardLogger)
	if err != nil {
		t.Fatalf("inventory.Read: %v", err)
	}
	connections, err := attribution.Read(procRoot, fixtureInventory, discardLogger)
	if err != nil {
		t.Fatalf("attribution.Read: %v", err)
	}
	database, err := store.Open(t.Context(), t.TempDir(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() { _ = database.Close() })

	routeSnapshots, err := routes.Snapshots(routes.Classify(fixtureInventory, connections, probeResults, nil))
	if err != nil {
		t.Fatalf("routes.Snapshots: %v", err)
	}
	aggregator := aggregate.New()
	for minuteIndex := range 2 {
		minuteStart := fixtureNow.Truncate(time.Minute).Add(time.Duration(minuteIndex-2) * time.Minute)
		aggregator.Add(aggregate.Sample{Time: minuteStart, Connections: connections})
	}
	for _, minute := range aggregator.TakeAllMinutes() {
		minute.Routes = routeSnapshots
		if err := database.WriteMinute(t.Context(), minute); err != nil {
			t.Fatalf("WriteMinute: %v", err)
		}
	}
	return database
}
