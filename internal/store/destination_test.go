package store

import (
	"cmp"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/ipclass"
)

func TestSummariseDestinationsRanksEachContainersDestinationsInTheRange(t *testing.T) {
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
			tcpDestination("app-2", "198.51.100.3:443", 9),
		},
	} {
		if err := store.WriteMinute(t.Context(), Minute{Start: firstMinute.Add(time.Duration(minuteIndex) * time.Minute), Destinations: destinations}); err != nil {
			t.Fatalf("WriteMinute: %v", err)
		}
	}

	got, err := store.SummariseDestinations(t.Context(), firstMinute, firstMinute.Add(2*time.Minute), 2, nil)
	if err != nil {
		t.Fatalf("SummariseDestinations: %v", err)
	}

	want := []DestinationSummary{
		{ContainerName: "(host)", TopDestinations: []Destination{tcpDestination("(host)", "203.0.113.1:443", 1)}, DestinationCount: 1, ConnectionMinutes: 1},
		{
			ContainerName:     "app-1",
			TopDestinations:   []Destination{tcpDestination("app-1", "198.51.100.1:443", 5), tcpDestination("app-1", "198.51.100.2:443", 3)},
			DestinationCount:  3,
			ConnectionMinutes: 10,
		},
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("SummariseDestinations =\n%+v\nwant\n%+v", got, want)
	}
}

func TestSummariseDestinationsCountsEachPublicDestinationReachedWhileRoutedThroughAProxy(t *testing.T) {
	store := openStore(t, t.TempDir())
	firstMinute := time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC)
	proxyAddress := netip.MustParseAddrPort("172.18.0.5:8888")
	publicDestinationsByMinute := [][]string{{"198.51.100.1:443"}, {"198.51.100.1:443", "198.51.100.1:8443"}, {"198.51.100.2:443"}}
	for minuteIndex, routeKind := range []string{"proxy", "possible_proxy", "direct"} {
		routeSnapshot := RouteSnapshot{ContainerName: "app-1", Kind: routeKind}
		if routeKind != "direct" {
			routeSnapshot.ProxyAddress, routeSnapshot.ProxyContainerName = proxyAddress, "vpn-1"
		}
		destinations := []Destination{
			tcpDestination("app-1", proxyAddress.String(), 5),
			tcpDestination("app-1", "192.168.1.1:53", 1),
			tcpDestination("app-2", "198.51.100.1:443", 7),
		}
		for _, publicDestination := range publicDestinationsByMinute[minuteIndex] {
			destinations = append(destinations, tcpDestination("app-1", publicDestination, 60))
		}
		minute := Minute{
			Start:        firstMinute.Add(time.Duration(minuteIndex) * time.Minute),
			Routes:       []RouteSnapshot{routeSnapshot, {ContainerName: "app-2", Kind: "direct"}},
			Destinations: destinations,
		}
		if err := store.WriteMinute(t.Context(), minute); err != nil {
			t.Fatalf("WriteMinute: %v", err)
		}
	}

	summaries, err := store.SummariseDestinations(t.Context(), firstMinute, firstMinute.Add(3*time.Minute), 1, nil)
	if err != nil {
		t.Fatalf("SummariseDestinations: %v", err)
	}

	got := map[string]int{}
	for _, summary := range summaries {
		got[summary.ContainerName] = summary.BypassDestinations
	}
	if want := map[string]int{"app-1": 2, "app-2": 0}; !reflect.DeepEqual(got, want) {
		t.Errorf("bypass destinations = %v, want %v: the two public destinations in the proxied minutes, each once however many connections and minutes it had, and not the proxy, the LAN, the direct minute or the direct container", got, want)
	}
}

func TestSummariseDestinationsMatchesTheMinutesOverAnyRangeAndAfterRetention(t *testing.T) {
	store := openStore(t, t.TempDir())
	random := rand.New(rand.NewPCG(1, 2))
	firstMinute := time.Date(2026, 12, 14, 21, 0, 0, 0, time.UTC)
	const minuteCount = 4 * 24 * 60
	addresses := []string{"198.51.100.1:443", "198.51.100.2:443", "192.168.1.1:53", "172.18.0.5:8888", "203.0.113.9:51820"}
	var written []Minute
	for minuteIndex := 0; minuteIndex < minuteCount; {
		minute := Minute{Start: firstMinute.Add(time.Duration(minuteIndex) * time.Minute)}
		for _, containerName := range []string{"app-1", "app-2"} {
			routeKind := []string{"direct", "proxy", "possible_proxy"}[random.IntN(3)]
			routeSnapshot := RouteSnapshot{ContainerName: containerName, Kind: routeKind}
			if routeKind != "direct" {
				routeSnapshot.ProxyAddress = netip.MustParseAddrPort("172.18.0.5:8888")
			}
			minute.Routes = append(minute.Routes, routeSnapshot)
			for _, address := range addresses {
				if random.IntN(2) == 0 {
					minute.Destinations = append(minute.Destinations, tcpDestination(containerName, address, 1+random.IntN(3)))
				}
			}
		}
		if err := store.WriteMinute(t.Context(), minute); err != nil {
			t.Fatalf("WriteMinute: %v", err)
		}
		written = append(written, minute)
		if random.IntN(4) != 0 {
			minuteIndex += 1 + random.IntN(90)
		}
	}
	lastMinute := firstMinute.Add(minuteCount * time.Minute)

	checkRandomRanges := func(t *testing.T, earliest time.Time, minutes []Minute) {
		t.Helper()
		for range 40 {
			from := earliest.Add(time.Duration(random.Int64N(int64(lastMinute.Sub(earliest)))))
			to := from.Add(time.Duration(random.Int64N(int64(lastMinute.Sub(from)) + 1)))
			if random.IntN(4) == 0 {
				from = from.Truncate(24 * time.Hour)
			}
			got, err := store.SummariseDestinations(t.Context(), from, to, 3, nil)
			if err != nil {
				t.Fatalf("SummariseDestinations: %v", err)
			}
			if want := summariseMinutes(minutes, from, to, 3); !reflect.DeepEqual(got, want) {
				t.Fatalf("SummariseDestinations from %v to %v =\n%+v\nwant the totals of the minutes in it\n%+v", from, to, got, want)
			}
		}
	}

	checkDayTotals(t, store, written)
	checkRandomRanges(t, firstMinute, written)

	cutoff := firstMinute.Add(30*time.Hour + 17*time.Minute)
	if err := store.DeleteBefore(t.Context(), cutoff); err != nil {
		t.Fatalf("DeleteBefore: %v", err)
	}
	kept := slices.DeleteFunc(written, func(minute Minute) bool { return minute.Start.Before(cutoff) })
	checkDayTotals(t, store, kept)
	checkRandomRanges(t, firstMinute, kept)
}

func TestMigrationAddsUpTheDaysOfExistingMinutes(t *testing.T) {
	dataDir := t.TempDir()
	var logs strings.Builder
	store, err := Open(t.Context(), dataDir, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if logs.Len() > 0 {
		t.Errorf("creating the database logged %q, want nothing, since there's nothing to upgrade", logs.String())
	}
	execute(t, store, "DROP TABLE connections_day")
	execute(t, store, "PRAGMA user_version = 2")
	containerID := insertContainers(t, store, "app-1")["app-1"]
	day := time.Date(2026, 12, 18, 0, 0, 0, 0, time.UTC).Unix()
	for _, minuteSecond := range []int64{day, day + 60, day + 86340, day + 86400} {
		execute(t, store, "INSERT INTO connections_minute VALUES (?, ?, 'tcp', '198.51.100.7', 443, 2, NULL)", containerID, minuteSecond)
	}
	execute(t, store, "INSERT INTO route_snapshots (container_id, observed_at, kind, proxy_address) VALUES (?, ?, 'proxy', '172.18.0.5:8888')", containerID, day+60)
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	logs.Reset()
	migratedStore, err := Open(t.Context(), dataDir, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { _ = migratedStore.Close() })

	want := []string{fmt.Sprintf("%d tcp 198.51.100.7 443 6 2", day), fmt.Sprintf("%d tcp 198.51.100.7 443 2 0", day+86400)}
	if got := queryStrings(t, migratedStore, "SELECT concat_ws(' ', day, protocol, destination_address, destination_port, connection_minutes, proxied_connection_minutes) FROM connections_day ORDER BY day"); !slices.Equal(got, want) {
		t.Errorf("connections_day = %v, want %v", got, want)
	}
	if !strings.Contains(logs.String(), "upgrading the database") || !strings.Contains(logs.String(), "upgraded the database") {
		t.Errorf("logs = %q, want them to say the database is being upgraded and when it's done, so a slow start doesn't look hung", logs.String())
	}
}

func TestReadQueriesSeekEachContainerInsteadOfScanning(t *testing.T) {
	store := openStore(t, t.TempDir())
	largeTables := []string{"connections_minute", "connections_day", "route_snapshots", "traffic_minute"}

	for _, query := range []string{currentRoutesQuery, latestRoutesQuery, connectionsInRangeQuery, proxiedMinutesQuery, dayTotalsQuery, trafficInRangeQuery} {
		for _, planStep := range queryPlan(t, store, query) {
			for _, table := range largeTables {
				if strings.HasPrefix(planStep, "SCAN "+table) {
					t.Errorf("query plan for %q has %q, which reads every row of %s; keep the container_id condition so SQLite seeks each container's primary-key range", query, planStep, table)
				}
			}
			if planStep == "USE TEMP B-TREE FOR GROUP BY" {
				t.Errorf("query plan for %q has %q, which sorts every row in the range in memory (temp_store is MEMORY): about 1.4 GiB for 30 days on a large database; add up in Go, or group in the order of the primary key", query, planStep)
			}
		}
	}
	for _, routeQuery := range []string{currentRoutesQuery, latestRoutesQuery} {
		if planSteps := queryPlan(t, store, routeQuery); !slices.Contains(planSteps, "SEARCH route USING PRIMARY KEY (container_id=? AND observed_at=?)") {
			t.Errorf("query plan for %q = %q, want each container's route looked up by its minute; keep the CROSS JOIN, which makes SQLite go through the containers first instead of every route", routeQuery, planSteps)
		}
	}
}

func summariseMinutes(minutes []Minute, from, to time.Time, topDestinationLimit int) []DestinationSummary {
	type key struct {
		containerName string
		protocol      conntrack.Protocol
		address       netip.AddrPort
	}
	routeKinds := storedRouteKinds(minutes)
	connectionMinutes, proxied := map[key]int{}, map[key]bool{}
	for _, minute := range minutes {
		if minute.Start.Before(from) || !minute.Start.Before(to) {
			continue
		}
		for _, destination := range minute.Destinations {
			destinationKey := key{destination.ContainerName, destination.Protocol, destination.Address}
			connectionMinutes[destinationKey] += destination.ConnectionCount
			if routeKind := routeKinds[containerMinute{destination.ContainerName, minute.Start}]; routeKind == "proxy" || routeKind == "possible_proxy" {
				proxied[destinationKey] = true
			}
		}
	}
	summariesByContainer := map[string]*DestinationSummary{}
	for destinationKey, count := range connectionMinutes {
		summary, found := summariesByContainer[destinationKey.containerName]
		if !found {
			summary = &DestinationSummary{ContainerName: destinationKey.containerName}
			summariesByContainer[destinationKey.containerName] = summary
		}
		summary.DestinationCount++
		summary.ConnectionMinutes += count
		if proxied[destinationKey] && ipclass.IsPublic(destinationKey.address.Addr()) {
			summary.BypassDestinations++
		}
		summary.TopDestinations = append(summary.TopDestinations, Destination{ContainerName: destinationKey.containerName, Protocol: destinationKey.protocol, Address: destinationKey.address, ConnectionCount: count})
	}
	var summaries []DestinationSummary
	for _, summary := range summariesByContainer {
		slices.SortFunc(summary.TopDestinations, compareByConnectionCount)
		summary.TopDestinations = summary.TopDestinations[:min(topDestinationLimit, len(summary.TopDestinations))]
		summaries = append(summaries, *summary)
	}
	slices.SortFunc(summaries, func(a, b DestinationSummary) int { return cmp.Compare(a.ContainerName, b.ContainerName) })
	return summaries
}

type containerMinute struct {
	containerName string
	start         time.Time
}

func storedRouteKinds(minutes []Minute) map[containerMinute]string {
	routeKinds := map[containerMinute]string{}
	for _, minute := range minutes {
		for _, route := range minute.Routes {
			if _, found := routeKinds[containerMinute{route.ContainerName, minute.Start}]; !found {
				routeKinds[containerMinute{route.ContainerName, minute.Start}] = route.Kind
			}
		}
	}
	return routeKinds
}

func checkDayTotals(t *testing.T, store *Store, minutes []Minute) {
	t.Helper()
	type dayDestination struct {
		containerName string
		day           time.Time
		destination   string
	}
	routeKinds := storedRouteKinds(minutes)
	connectionMinutes, proxiedConnectionMinutes := map[dayDestination]int{}, map[dayDestination]int{}
	for _, minute := range minutes {
		for _, destination := range minute.Destinations {
			key := dayDestination{destination.ContainerName, minute.Start.Truncate(24 * time.Hour), fmt.Sprintf("%s %s %d", destination.Protocol, destination.Address.Addr(), destination.Address.Port())}
			connectionMinutes[key] += destination.ConnectionCount
			if routeKind := routeKinds[containerMinute{destination.ContainerName, minute.Start}]; routeKind == "proxy" || routeKind == "possible_proxy" {
				proxiedConnectionMinutes[key] += destination.ConnectionCount
			}
		}
	}
	var want []string
	for key, count := range connectionMinutes {
		want = append(want, fmt.Sprintf("%s %d %s %d %d", key.containerName, key.day.Unix(), key.destination, count, proxiedConnectionMinutes[key]))
	}
	slices.Sort(want)
	got := queryStrings(t, store, "SELECT concat_ws(' ', name, day, protocol, destination_address, destination_port, connection_minutes, proxied_connection_minutes) FROM connections_day JOIN containers ON id = container_id")
	slices.Sort(got)
	if !slices.Equal(got, want) {
		t.Fatalf("connections_day =\n%s\nwant the totals of the minutes\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
}

func tcpDestination(containerName, address string, connectionCount int) Destination {
	return Destination{ContainerName: containerName, Protocol: conntrack.ProtocolTCP, Address: netip.MustParseAddrPort(address), ConnectionCount: connectionCount}
}
