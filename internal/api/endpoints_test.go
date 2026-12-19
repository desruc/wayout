package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/desruc/wayout/internal/aggregate"
	"github.com/desruc/wayout/internal/attribution"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/probe"
	"github.com/desruc/wayout/internal/routes"
	"github.com/desruc/wayout/internal/snapshot/snapshottest"
	"github.com/desruc/wayout/internal/store"
)

const fixtureFolder = "../../testdata/snapshots/server-1"

var (
	fixtureNow          = time.Date(2026, 12, 19, 10, 30, 20, 0, time.UTC)
	fixtureProxyAddress = netip.MustParseAddrPort("172.18.0.3:1050")
)

func TestContainersShowEachContainersRouteBypassesAndTopDestinations(t *testing.T) {
	database := fixtureStore(t, nil)
	bypassMinute := store.Minute{Start: fixtureNow.Truncate(time.Minute).Add(-time.Minute), Destinations: []store.Destination{
		{ContainerName: "app-6", Protocol: conntrack.ProtocolTCP, Address: netip.MustParseAddrPort("203.0.113.50:443"), ConnectionCount: 1},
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
	wantProxyRoute := containerRoute{Kind: "possible_proxy", Proxy: &routeProxy{Container: "vpn-1", Endpoint: fixtureProxyAddress}}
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
		{Protocol: conntrack.ProtocolTCP, Destination: netip.MustParseAddrPort("203.0.113.50:443"), ConnectionMinutes: 1},
	}
	if got := rowsByName["app-6"].TopDestinations; !slices.Equal(got, wantAppDestinations) {
		t.Errorf("app-6 top destinations = %+v, want %+v", got, wantAppDestinations)
	}
}

func TestSummaryShowsEachExitWithItsStatus(t *testing.T) {
	verifiedProxy := map[netip.AddrPort]probe.Result{fixtureProxyAddress: {Verdict: probe.VerdictProxy, Protocol: probe.ProtocolHTTP}}
	directExitIP, vpnExitIP := netip.MustParseAddr("203.0.113.7"), netip.MustParseAddr("198.51.100.4")
	directCheck := store.ExitIPCheck{CheckedAt: fixtureNow.Add(-20 * time.Minute), ExitAddress: directExitIP}
	proxyCheck := store.ExitIPCheck{CheckedAt: fixtureNow.Add(-5 * time.Minute), ProxyAddress: fixtureProxyAddress, ExitAddress: vpnExitIP}
	failedProxyCheck := store.ExitIPCheck{CheckedAt: fixtureNow.Add(-time.Minute), ProxyAddress: fixtureProxyAddress}
	proxies := []summaryProxy{{Endpoint: fixtureProxyAddress, Verdict: "proxy"}}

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
				{Kind: "vpn", Container: "vpn-1", Proxies: []summaryProxy{{Endpoint: fixtureProxyAddress, Verdict: "not_probed"}}, Status: exitIPNotChecked},
			},
		},
		{
			name:         "a VPN whose proxy needs a password isn't checked",
			probeResults: map[netip.AddrPort]probe.Result{fixtureProxyAddress: {Verdict: probe.VerdictProxyNeedsPassword, Protocol: probe.ProtocolSOCKS5}},
			exitIPCheck:  true,
			checks:       []store.ExitIPCheck{directCheck},
			want: []summaryRoute{
				{Kind: "direct", Status: exitIPChecked, ExitIP: directExitIP, CheckedAt: directCheck.CheckedAt},
				{Kind: "vpn", Container: "vpn-1", Proxies: []summaryProxy{{Endpoint: fixtureProxyAddress, Verdict: "proxy_needs_password"}}, Status: exitIPNotChecked},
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

func TestEndpointsWithARangeAnswerForEachSince(t *testing.T) {
	database := fixtureStore(t, nil)
	wantTo := time.Date(2026, 12, 19, 10, 30, 0, 0, time.UTC)

	for _, path := range []string{"/api/containers"} {
		for since, wantLength := range map[string]time.Duration{"": 24 * time.Hour, "?since=1h": time.Hour, "?since=24h": 24 * time.Hour, "?since=7d": 7 * 24 * time.Hour, "?since=30d": 30 * 24 * time.Hour} {
			var got struct{ From, To time.Time }
			getJSON(t, database, true, path+since, &got)
			if !got.To.Equal(wantTo) || !got.From.Equal(wantTo.Add(-wantLength)) {
				t.Errorf("GET %s%s range = %v to %v, want the %v to %v", path, since, got.From, got.To, wantLength, wantTo)
			}
		}
		for _, since := range []string{"?since=2h", "?since=", "?since=24H", "?since=1h&since=24h"} {
			recorder := serve(database, true, path+since)
			if recorder.Code != http.StatusBadRequest || recorder.Body.String() != `{"error":"since must be 1h, 24h, 7d or 30d"}`+"\n" {
				t.Errorf("GET %s%s = %d %s, want 400 with a JSON error", path, since, recorder.Code, recorder.Body.String())
			}
		}
	}
}

func serve(database *store.Store, exitIPCheck bool, path string) *httptest.ResponseRecorder {
	recorder := httptest.NewRecorder()
	handler := newHandler(endpoints{store: database, exitIPCheck: exitIPCheck, now: func() time.Time { return fixtureNow }, logger: discardLogger})
	handler.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))
	return recorder
}

func getJSON(t *testing.T, database *store.Store, exitIPCheck bool, path string, response any) string {
	t.Helper()
	recorder := serve(database, exitIPCheck, path)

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

	routeSnapshots, err := routes.Snapshots(routes.Classify(fixtureInventory, connections, probeResults))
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
