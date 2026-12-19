package store

import (
	"maps"
	"net/netip"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/desruc/wayout/internal/conntrack"
)

func TestTopDestinationsRankEachContainersDestinationsInTheRange(t *testing.T) {
	store := openStore(t, t.TempDir())
	firstMinute := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	for minuteIndex, destinations := range [][]Destination{
		{
			tcpDestination("app-1", "198.51.100.1:443", 1),
			tcpDestination("app-1", "198.51.100.2:443", 3),
			tcpDestination("(host)", "203.0.113.1:443", 1),
		},
		{
			tcpDestination("app-1", "198.51.100.1:443", 4),
			tcpDestination("app-1", "198.51.100.3:443", 2),
		},
		{
			tcpDestination("app-1", "198.51.100.3:443", 9),
		},
	} {
		if err := store.WriteMinute(t.Context(), Minute{Start: firstMinute.Add(time.Duration(minuteIndex) * time.Minute), Destinations: destinations}); err != nil {
			t.Fatalf("WriteMinute: %v", err)
		}
	}

	got, err := store.TopDestinations(t.Context(), firstMinute, firstMinute.Add(2*time.Minute), 2)
	if err != nil {
		t.Fatalf("TopDestinations: %v", err)
	}

	want := []Destination{
		tcpDestination("(host)", "203.0.113.1:443", 1),
		tcpDestination("app-1", "198.51.100.1:443", 5),
		tcpDestination("app-1", "198.51.100.2:443", 3),
	}
	if !slices.Equal(got, want) {
		t.Errorf("TopDestinations =\n%+v\nwant\n%+v", got, want)
	}
}

func TestBypassDestinationCountsCountEachPublicDestinationReachedWhileRoutedThroughAProxy(t *testing.T) {
	store := openStore(t, t.TempDir())
	firstMinute := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	proxyAddress := netip.MustParseAddrPort("172.18.0.5:8888")
	publicDestinationsByMinute := [][]string{{"198.51.100.1:443"}, {"198.51.100.1:443", "198.51.100.1:8443"}, {"198.51.100.2:443"}}
	for minuteIndex, routeKind := range []string{"proxy", "possible_proxy", "direct"} {
		minuteStart := firstMinute.Add(time.Duration(minuteIndex) * time.Minute)
		routeSnapshot := RouteSnapshot{ContainerName: "app-1", Kind: routeKind}
		if routeKind != "direct" {
			routeSnapshot.ProxyAddress, routeSnapshot.ProxyContainerName = proxyAddress, "vpn-1"
		}
		if err := store.WriteRoutes(t.Context(), minuteStart, []RouteSnapshot{routeSnapshot, {ContainerName: "app-2", Kind: "direct"}}); err != nil {
			t.Fatalf("WriteRoutes: %v", err)
		}
		destinations := []Destination{
			tcpDestination("app-1", proxyAddress.String(), 5),
			tcpDestination("app-1", "192.168.1.1:53", 1),
			tcpDestination("app-2", "198.51.100.1:443", 7),
		}
		for _, publicDestination := range publicDestinationsByMinute[minuteIndex] {
			destinations = append(destinations, tcpDestination("app-1", publicDestination, 60))
		}
		if err := store.WriteMinute(t.Context(), Minute{Start: minuteStart, Destinations: destinations}); err != nil {
			t.Fatalf("WriteMinute: %v", err)
		}
	}

	got, err := store.BypassDestinationCounts(t.Context(), firstMinute, firstMinute.Add(3*time.Minute))
	if err != nil {
		t.Fatalf("BypassDestinationCounts: %v", err)
	}

	if want := map[string]int{"app-1": 2}; !maps.Equal(got, want) {
		t.Errorf("BypassDestinationCounts = %v, want %v: the two public destinations in the proxied minutes, each once however many connections and minutes it had, and not the proxy, the LAN, the direct minute or the direct container", got, want)
	}
}

func TestReadQueriesSeekEachContainerInsteadOfScanning(t *testing.T) {
	store := openStore(t, t.TempDir())
	largeTables := []string{"connections_minute", "route_snapshots"}

	for _, query := range []string{currentRoutesQuery, latestRoutesQuery, destinationsInRangeQuery, proxiedDestinationsQuery} {
		for _, planStep := range queryPlan(t, store, query) {
			for _, table := range largeTables {
				if strings.HasPrefix(planStep, "SCAN "+table) {
					t.Errorf("query plan for %q has %q, which reads every row of %s; keep the container_id condition so SQLite seeks each container's primary-key range", query, planStep, table)
				}
			}
			if planStep == "USE TEMP B-TREE FOR GROUP BY" {
				t.Errorf("query plan for %q has %q, which sorts every row in the range in memory (temp_store is MEMORY): about 1.4 GiB for 30 days on a large database; add up in Go, or use DISTINCT, which keeps only distinct rows", query, planStep)
			}
		}
	}
	for _, routeQuery := range []string{currentRoutesQuery, latestRoutesQuery} {
		if planSteps := queryPlan(t, store, routeQuery); !slices.Contains(planSteps, "SEARCH route USING PRIMARY KEY (container_id=? AND observed_at=?)") {
			t.Errorf("query plan for %q = %q, want each container's route looked up by its minute; keep the CROSS JOIN, which makes SQLite go through the containers first instead of every route", routeQuery, planSteps)
		}
	}
	if planSteps := queryPlan(t, store, destinationsInRangeQuery); !slices.Contains(planSteps, "SEARCH connection USING PRIMARY KEY (container_id=? AND minute>? AND minute<?)") {
		t.Errorf("query plan for the destinations in a range = %q, want each container's connections looked up by its minutes; keep the CROSS JOIN, which makes SQLite go through the containers first instead of every connection", planSteps)
	}
	if planSteps := queryPlan(t, store, proxiedDestinationsQuery); !slices.Contains(planSteps, "SEARCH connection USING PRIMARY KEY (container_id=? AND minute=?)") {
		t.Errorf("query plan for the bypass destinations = %q, want connections looked up by container and minute; keep the CROSS JOIN, which makes SQLite read the proxied minutes from route_snapshots first instead of every connection in the range", planSteps)
	}
}

func tcpDestination(containerName, address string, connectionCount int) Destination {
	return Destination{ContainerName: containerName, Protocol: conntrack.ProtocolTCP, Address: netip.MustParseAddrPort(address), ConnectionCount: connectionCount}
}
