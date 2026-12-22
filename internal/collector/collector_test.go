package collector

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/desruc/wayout/internal/aggregate"
	"github.com/desruc/wayout/internal/attribution"
	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/exitip"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/netdev"
	"github.com/desruc/wayout/internal/probe"
	"github.com/desruc/wayout/internal/routes"
	"github.com/desruc/wayout/internal/snapshot/snapshottest"
	"github.com/desruc/wayout/internal/store"
)

const fixtureFolder = "../../testdata/snapshots/server-1"

var (
	discardLogger = slog.New(slog.DiscardHandler)
	vpnContainer  = inventory.Container{
		Name:       "vpn-1",
		Addresses:  map[string]netip.Addr{"network-1": netip.MustParseAddr("172.18.0.2")},
		PID:        100,
		Namespace:  inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "vpn-1"},
		Interfaces: []string{"lo", "eth0", "tun0"},
	}
	proxyClient = inventory.Container{
		Name:       "app-1",
		Addresses:  map[string]netip.Addr{"network-1": netip.MustParseAddr("172.18.0.3")},
		PID:        200,
		Namespace:  inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "app-1"},
		Interfaces: []string{"lo", "eth0"},
	}
	proxyClientSharer = inventory.Container{
		Name:       "app-2",
		PID:        300,
		Namespace:  inventory.Namespace{Kind: inventory.SharedNamespace, Owner: "app-1"},
		Interfaces: []string{"lo", "eth0"},
	}
	proxyEndpoint   = netip.MustParseAddrPort("172.18.0.2:8888")
	proxyConnection = attribution.Connection{
		Namespace:        vpnContainer.Namespace,
		Direction:        attribution.IncomingFromContainer,
		Client:           proxyClient.Namespace,
		Protocol:         conntrack.ProtocolTCP,
		Original:         conntrack.Tuple{Source: netip.MustParseAddrPort("172.18.0.3:40000"), Destination: proxyEndpoint},
		DestinationClass: attribution.SameHost,
	}
	bypassConnection = attribution.Connection{
		Namespace:        proxyClient.Namespace,
		Direction:        attribution.Outgoing,
		Protocol:         conntrack.ProtocolTCP,
		Original:         conntrack.Tuple{Source: netip.MustParseAddrPort("172.18.0.3:40001"), Destination: netip.MustParseAddrPort("203.0.113.10:443")},
		DestinationClass: attribution.Public,
	}
)

func TestRunRecordsEveryMinuteAndTheUnfinishedMinuteOnShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		database, dataDir := openStore(t)
		var sampleCount uint64
		collector := testCollector(sampleFunc(func(inventory.Inventory) (aggregate.Sample, error) {
			sampleCount++
			return aggregate.Sample{
				Time: time.Now(),
				InterfacesByNamespace: map[inventory.Namespace][]netdev.Interface{
					proxyClient.Namespace: {{Name: "eth0", ReceivedBytes: 1000 * sampleCount, TransmittedBytes: 100 * sampleCount}},
				},
				Connections: []attribution.Connection{proxyConnection, bypassConnection},
			}, nil
		}))
		start := time.Now()
		ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute+30*time.Second)
		defer cancel()

		if err := collector.Run(ctx, database); err != nil {
			t.Fatalf("Run: %v", err)
		}

		minuteSeconds := []int64{start.Unix(), start.Unix() + 60, start.Unix() + 120, start.Unix() + 180}
		var wantRoutes, wantDestinations []string
		for _, minuteSecond := range minuteSeconds {
			wantRoutes = append(wantRoutes,
				minuteRow("app-1", minuteSecond, "proxy 172.18.0.2:8888"),
				minuteRow("app-2", minuteSecond, "shared_namespace app-1"),
				minuteRow("vpn-1", minuteSecond, "vpn"),
			)
			wantDestinations = append(wantDestinations,
				minuteRow("app-1", minuteSecond, "172.18.0.2:8888 1"),
				minuteRow("app-1", minuteSecond, "203.0.113.10:443 1"),
			)
		}
		slices.Sort(wantRoutes)
		slices.Sort(wantDestinations)
		wantTraffic := []string{
			minuteRow("app-1", minuteSeconds[0], "5000 500"),
			minuteRow("app-1", minuteSeconds[1], "6000 600"),
			minuteRow("app-1", minuteSeconds[2], "6000 600"),
			minuteRow("app-1", minuteSeconds[3], "3000 300"),
		}
		startDay := start.Unix() - start.Unix()%86400
		wantDays := []string{
			minuteRow("app-1", startDay, "172.18.0.2:8888 4 4"),
			minuteRow("app-1", startDay, "203.0.113.10:443 4 4"),
		}
		for _, check := range []struct {
			query string
			want  []string
		}{
			{"SELECT concat_ws(' ', container.name, observed_at, kind, coalesce(namespace.name, proxy_address)) FROM route_snapshots JOIN containers AS container ON container.id = container_id LEFT JOIN containers AS namespace ON namespace.id = namespace_container_id ORDER BY 1", wantRoutes},
			{"SELECT concat_ws(' ', name, minute, destination_address || ':' || destination_port, connection_count) FROM connections_minute JOIN containers ON id = container_id ORDER BY 1", wantDestinations},
			{"SELECT concat_ws(' ', name, minute, received_bytes, transmitted_bytes) FROM traffic_minute JOIN containers ON id = container_id ORDER BY 1", wantTraffic},
			{"SELECT concat_ws(' ', name, day, destination_address || ':' || destination_port, connection_minutes, proxied_connection_minutes) FROM connections_day JOIN containers ON id = container_id ORDER BY 1", wantDays},
		} {
			if got := queryStrings(t, dataDir, check.query); !slices.Equal(got, check.want) {
				t.Errorf("%s =\n%v\nwant\n%v", check.query, strings.Join(got, "\n"), strings.Join(check.want, "\n"))
			}
		}
	})
}

func TestIdleProxyClientKeepsItsRouteForExitIPChecks(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		database, _ := openStore(t)
		start := time.Now()
		lastProxyUse := start.Add(time.Minute)
		collector := testCollector(sampleFunc(func(inventory.Inventory) (aggregate.Sample, error) {
			if time.Now().After(lastProxyUse) {
				return aggregate.Sample{Time: time.Now()}, nil
			}
			return aggregate.Sample{Time: time.Now(), Connections: []attribution.Connection{proxyConnection}}, nil
		}))
		var listedTimes []time.Time
		var listedProxyRoute []bool
		wantProxyRoute, err := exitip.ProxyRoute(probe.ProtocolHTTP, proxyEndpoint)
		if err != nil {
			t.Fatal(err)
		}
		collector.runExitIPChecks = func(ctx context.Context, _ map[netip.AddrPort]time.Time, listRoutes func() []exitip.Route, _ func(exitip.Result)) {
			for {
				listedTimes = append(listedTimes, time.Now())
				listedProxyRoute = append(listedProxyRoute, slices.Contains(listRoutes(), wantProxyRoute))
				select {
				case <-ctx.Done():
					return
				case <-time.After(time.Minute):
				}
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
		defer cancel()

		if err := collector.Run(ctx, database); err != nil {
			t.Fatalf("Run: %v", err)
		}

		for index, listedTime := range listedTimes {
			idleFor := listedTime.Sub(lastProxyUse)
			switch {
			case listedTime.Sub(start) >= 2*time.Minute && idleFor < routeWindow && !listedProxyRoute[index]:
				t.Errorf("proxy route was missing from the exit-IP routes %v after its client's last connection, want it kept for %v", idleFor, routeWindow)
			case idleFor > routeWindow+time.Minute && listedProxyRoute[index]:
				t.Errorf("proxy route was still listed %v after its client's last connection, want it dropped after %v", idleFor, routeWindow)
			}
		}
	})
}

func TestIdleProxyClientKeepsItsRouteForADayAcrossARestart(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		database, dataDir := openStore(t)
		start := time.Now()
		firstUse, lastUse := start.Add(10*time.Minute), start.Add(11*time.Minute)
		earlyBypass, idleBypass := start.Add(5*time.Minute), start.Add(45*time.Minute)
		sampler := sampleFunc(func(inventory.Inventory) (aggregate.Sample, error) {
			sample := aggregate.Sample{Time: time.Now()}
			switch minute := sample.Time.Truncate(time.Minute); {
			case !minute.Before(firstUse) && !minute.After(lastUse):
				sample.Connections = []attribution.Connection{proxyConnection}
			case minute.Equal(earlyBypass) || minute.Equal(idleBypass):
				sample.Connections = []attribution.Connection{bypassConnection}
			}
			return sample, nil
		})
		for _, runStart := range []time.Time{start, start.Add(24 * time.Hour)} {
			time.Sleep(time.Until(runStart))
			ctx, cancel := context.WithTimeout(t.Context(), time.Hour)
			err := testCollector(sampler).Run(ctx, database)
			cancel()
			if err != nil {
				t.Fatalf("Run: %v", err)
			}
		}

		expiry := lastUse.Add(24 * time.Hour)
		want := []string{
			fmt.Sprintf("%d direct", start.Unix()),
			fmt.Sprintf("%d proxy", firstUse.Unix()),
			fmt.Sprintf("%d direct", expiry.Unix()+60),
		}
		routeChanges := queryStrings(t, dataDir, "SELECT observed_at || ' ' || kind FROM (SELECT observed_at, kind, lag(kind) OVER (ORDER BY observed_at) AS previous_kind FROM route_snapshots JOIN containers ON id = container_id WHERE name = 'app-1') WHERE kind IS NOT previous_kind ORDER BY observed_at")
		if !slices.Equal(routeChanges, want) {
			t.Errorf("app-1's route changes = %v, want %v: a proxy from its first use until a day after its last", routeChanges, want)
		}

		latestRoutes, err := database.LatestRoutes(t.Context(), start, start.Add(20*time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if latestRoutes[0].ContainerName != "app-1" || !latestRoutes[0].ProxyLastUsedAt.Equal(lastUse) {
			t.Errorf("latest route = %+v, want app-1's proxy last used at %v", latestRoutes[0], lastUse)
		}
		for _, bypass := range []struct {
			minute time.Time
			want   int
		}{{earlyBypass, 0}, {idleBypass, 1}} {
			summaries, err := database.SummariseDestinations(t.Context(), bypass.minute, bypass.minute.Add(time.Minute), 5, nil)
			if err != nil {
				t.Fatal(err)
			}
			if len(summaries) != 1 || summaries[0].BypassDestinations != bypass.want {
				t.Errorf("destinations %v after the start = %+v, want %d bypasses", bypass.minute.Sub(start), summaries, bypass.want)
			}
		}
	})
}

func TestRunResumesExitIPChecksFromTheStoredOnes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		database, _ := openStore(t)
		lastDirectCheckTime := time.Now().Add(-10 * time.Minute).UTC()
		if err := database.WriteExitIPCheck(t.Context(), store.ExitIPCheck{CheckedAt: lastDirectCheckTime}); err != nil {
			t.Fatal(err)
		}
		collector := testCollector(sampleFunc(func(inventory.Inventory) (aggregate.Sample, error) {
			return aggregate.Sample{Time: time.Now()}, nil
		}))
		var gotLastCheckTimes map[netip.AddrPort]time.Time
		collector.runExitIPChecks = func(_ context.Context, lastCheckTimes map[netip.AddrPort]time.Time, _ func() []exitip.Route, _ func(exitip.Result)) {
			gotLastCheckTimes = lastCheckTimes
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()

		if err := collector.Run(ctx, database); err != nil {
			t.Fatalf("Run: %v", err)
		}

		if want := map[netip.AddrPort]time.Time{exitip.DirectRoute().ProxyEndpoint(): lastDirectCheckTime}; !maps.Equal(gotLastCheckTimes, want) {
			t.Errorf("exit-IP checker got last check times %v, want %v", gotLastCheckTimes, want)
		}
	})
}

func TestLookShowsTheFixture(t *testing.T) {
	database, _ := openStore(t)
	settings := config.Config{
		ProcRoot:    filepath.Join(fixtureFolder, "proc"),
		Docker:      snapshottest.ServeDocker(t, fixtureFolder),
		Retention:   30 * 24 * time.Hour,
		ProxyProbe:  false,
		ExitIPCheck: false,
	}
	collector, err := New(t.Context(), settings, discardLogger)
	if err != nil {
		t.Fatalf("New: %v", err)
	}

	picture, err := collector.Look(t.Context(), database)
	if err != nil {
		t.Fatalf("Look: %v", err)
	}

	routeKinds := map[routes.Kind][]string{}
	for _, route := range picture.Routes {
		routeKinds[route.Kind] = append(routeKinds[route.Kind], route.Container)
	}
	if want := []string{"vpn-1"}; !slices.Equal(routeKinds[routes.VPN], want) {
		t.Errorf("VPN routes = %v, want %v", routeKinds[routes.VPN], want)
	}
	if want := []string{"app-14", "app-18", "app-6"}; !slices.Equal(slices.Sorted(slices.Values(routeKinds[routes.PossibleProxy])), want) {
		t.Errorf("possible proxy routes = %v, want %v", routeKinds[routes.PossibleProxy], want)
	}
	if len(picture.Routes) != len(picture.Inventory.Containers) {
		t.Errorf("%d routes for %d containers, want one each", len(picture.Routes), len(picture.Inventory.Containers))
	}
	connectionCount := 0
	for _, destination := range picture.Destinations {
		connectionCount += destination.ConnectionCount
	}
	if connectionCount != 31 {
		t.Errorf("destinations count %d connections, want 31", connectionCount)
	}
	if len(picture.ExitIPChecks) != 0 {
		t.Errorf("exit-IP checks = %+v, want none in a new database", picture.ExitIPChecks)
	}
}

func TestNewRefusesAHostWithoutAConnectionTable(t *testing.T) {
	_, err := New(t.Context(), config.Config{ProcRoot: t.TempDir()}, discardLogger)
	if err == nil || !strings.Contains(err.Error(), "can't read the host's connection table") {
		t.Errorf("New with no host connection table = %v, want an error naming it", err)
	}
}

func TestStartingInventoryIsRefusedWhenNoContainersFilesCanBeRead(t *testing.T) {
	collector := testCollector(nil)
	collector.readInventory = func(context.Context) (inventory.Inventory, error) {
		return inventory.Inventory{UnreadableContainers: []inventory.UnreadableContainer{{Name: vpnContainer.Name, PID: vpnContainer.PID}, {Name: proxyClient.Name, PID: proxyClient.PID}}}, nil
	}

	_, err := collector.readStartingInventory(t.Context())

	if err == nil || !strings.Contains(err.Error(), "--pid=host") {
		t.Errorf("readStartingInventory with no readable container = %v, want an error naming --pid=host", err)
	}
}

func TestRunWarnsAboutAContainerThatStoppedBeforeARefreshReadIt(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		database, _ := openStore(t)
		var logs bytes.Buffer
		collector := testCollector(sampleFunc(func(inventory.Inventory) (aggregate.Sample, error) {
			return aggregate.Sample{Time: time.Now()}, nil
		}))
		collector.logger = slog.New(slog.NewTextHandler(&logs, nil))
		collector.readInventory = func(context.Context) (inventory.Inventory, error) {
			return inventory.Inventory{
				Containers:           []inventory.Container{vpnContainer},
				UnreadableContainers: []inventory.UnreadableContainer{{Name: proxyClient.Name, PID: proxyClient.PID}},
			}, nil
		}
		ctx, cancel := context.WithTimeout(t.Context(), 2*time.Minute)
		defer cancel()

		if err := collector.Run(ctx, database); err != nil {
			t.Fatalf("Run: %v", err)
		}

		if want := `msg="skipped a container that stopped while Wayout read it" container=app-1 pid=200`; !strings.Contains(logs.String(), want) {
			t.Errorf("logs = %s\nwant them to contain %s", logs.String(), want)
		}
	})
}

type sampleFunc func(inventory.Inventory) (aggregate.Sample, error)

func (sample sampleFunc) Sample(containerInventory inventory.Inventory) (aggregate.Sample, error) {
	return sample(containerInventory)
}

type proxyProber struct{}

func (proxyProber) Probe(_ context.Context, endpoint netip.AddrPort) (probe.Result, error) {
	if endpoint != proxyEndpoint {
		return probe.Result{Verdict: probe.VerdictNotProxy}, nil
	}
	return probe.Result{Verdict: probe.VerdictProxy, Protocol: probe.ProtocolHTTP, ExitIP: netip.MustParseAddr("203.0.113.7")}, nil
}

func testCollector(sampler Sampler) *Collector {
	containerInventory := inventory.Inventory{Containers: []inventory.Container{vpnContainer, proxyClient, proxyClientSharer}}
	return &Collector{
		retention:         30 * 24 * time.Hour,
		logger:            discardLogger,
		startingInventory: containerInventory,
		readInventory: func(context.Context) (inventory.Inventory, error) {
			return containerInventory, nil
		},
		sampler:         sampler,
		prober:          proxyProber{},
		runExitIPChecks: func(context.Context, map[netip.AddrPort]time.Time, func() []exitip.Route, func(exitip.Result)) {},
	}
}

func openStore(t *testing.T) (*store.Store, string) {
	t.Helper()
	dataDir := t.TempDir()
	database, err := store.Open(t.Context(), dataDir, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	return database, dataDir
}

func minuteRow(containerName string, minuteSecond int64, rest string) string {
	return fmt.Sprintf("%s %d %s", containerName, minuteSecond, rest)
}

func queryStrings(t *testing.T, dataDir, query string) []string {
	t.Helper()
	database, err := sql.Open("sqlite", filepath.Join(dataDir, "wayout.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = database.Close() }()
	rows, err := database.Query(query)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	var values []string
	for rows.Next() {
		var value string
		if err := rows.Scan(&value); err != nil {
			t.Fatal(err)
		}
		values = append(values, value)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return values
}
