package exitip

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"slices"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/probe"
)

var (
	exitIP      = netip.MustParseAddr("203.0.113.7")
	otherIP     = netip.MustParseAddr("203.0.113.8")
	thirdIP     = netip.MustParseAddr("203.0.113.9")
	noAnswer    = netip.Addr{}
	proxyRouteA = mustProxyRoute(probe.ProtocolHTTP, "172.18.0.5:8888")
	proxyRouteB = mustProxyRoute(probe.ProtocolSOCKS5, "172.18.0.6:1080")
)

func TestProxyRouteRefusesWhatIsNotAProxy(t *testing.T) {
	endpoint := netip.MustParseAddrPort("172.18.0.5:8888")
	tests := []struct {
		name     string
		protocol probe.Protocol
		endpoint netip.AddrPort
	}{
		{"no protocol or endpoint", "", netip.AddrPort{}},
		{"no protocol", "", endpoint},
		{"unknown protocol", "socks4", endpoint},
		{"no endpoint", probe.ProtocolHTTP, netip.AddrPort{}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if route, err := ProxyRoute(test.protocol, test.endpoint); err == nil {
				t.Errorf("ProxyRoute(%q, %v) = %+v, want an error", test.protocol, test.endpoint, route)
			}
		})
	}
}

func TestCheckTakesTheMajorityAnswer(t *testing.T) {
	tests := []struct {
		name           string
		answers        []netip.Addr
		wantOutcome    Outcome
		wantExitIP     netip.Addr
		wantAskedCount int
	}{
		{"all agree, so the third isn't asked", []netip.Addr{exitIP, exitIP, exitIP}, OutcomeFound, exitIP, 2},
		{"two agree and one differs", []netip.Addr{exitIP, otherIP, exitIP}, OutcomeFound, exitIP, 0},
		{"two agree and one fails", []netip.Addr{exitIP, noAnswer, exitIP}, OutcomeFound, exitIP, 0},
		{"all differ", []netip.Addr{exitIP, otherIP, thirdIP}, OutcomeNoMajority, noAnswer, 3},
		{"two differ and one fails", []netip.Addr{exitIP, otherIP, noAnswer}, OutcomeNoMajority, noAnswer, 3},
		{"only one answers", []netip.Addr{noAnswer, exitIP, noAnswer}, OutcomeFailed, noAnswer, 0},
		{"none answer", []netip.Addr{noAnswer, noAnswer, noAnswer}, OutcomeFailed, noAnswer, 3},
		{"a single provider answers", []netip.Addr{exitIP}, OutcomeFound, exitIP, 1},
		{"two providers disagree", []netip.Addr{exitIP, otherIP}, OutcomeNoMajority, noAnswer, 2},
		{"of four, two agree, one differs and one fails", []netip.Addr{exitIP, otherIP, exitIP, noAnswer}, OutcomeNoMajority, noAnswer, 4},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			providerURLs := make([]*url.URL, len(test.answers))
			answersByHost := map[string]netip.Addr{}
			for index, answer := range test.answers {
				providerURLs[index] = &url.URL{Scheme: "https", Host: "provider-" + strconv.Itoa(index) + ".example", Path: "/"}
				answersByHost[providerURLs[index].Host] = answer
			}
			checker := newTestChecker(t, config.Config{ExitIPCheck: true, IPProvidersDirect: providerURLs, IPProvidersTunnel: providerURLs})

			for range 20 {
				var askedHosts []string
				checker.askProvider = func(_ context.Context, _ Route, providerURL *url.URL) netip.Addr {
					askedHosts = append(askedHosts, providerURL.Host)
					return answersByHost[providerURL.Host]
				}

				result := checker.check(context.Background(), DirectRoute())

				if result.Outcome != test.wantOutcome || result.ExitIP != test.wantExitIP {
					t.Fatalf("check = %v %v, want %v %v", result.Outcome, result.ExitIP, test.wantOutcome, test.wantExitIP)
				}
				if test.wantAskedCount != 0 && len(askedHosts) != test.wantAskedCount {
					t.Fatalf("asked %d providers, want %d", len(askedHosts), test.wantAskedCount)
				}
				if distinctHosts := slices.Compact(slices.Sorted(slices.Values(askedHosts))); len(distinctHosts) != len(askedHosts) {
					t.Fatalf("asked the same provider twice: %v", askedHosts)
				}
			}
		})
	}
}

func TestCheckAsksDirectProvidersDirectlyAndTunnelProvidersThroughTheProxy(t *testing.T) {
	var directRequestCount atomic.Int32
	directProviderURLs := make([]*url.URL, 3)
	for index := range directProviderURLs {
		server := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
			directRequestCount.Add(1)
			_, _ = io.WriteString(writer, exitIP.String()+"\n")
		}))
		t.Cleanup(server.Close)
		directProviderURLs[index], _ = url.Parse(server.URL + "/ip")
	}
	tunnelProviderURLs := []*url.URL{
		{Scheme: "http", Host: "tunnel-provider-0.invalid", Path: "/ip"},
		{Scheme: "http", Host: "tunnel-provider-1.invalid", Path: "/ip"},
		{Scheme: "http", Host: "tunnel-provider-2.invalid", Path: "/ip"},
	}

	var proxyMutex sync.Mutex
	var proxyTargets []string
	proxy := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		proxyMutex.Lock()
		proxyTargets = append(proxyTargets, request.RequestURI)
		proxyMutex.Unlock()
		_, _ = io.WriteString(writer, otherIP.String()+"\n")
	}))
	t.Cleanup(proxy.Close)
	proxyRoute := mustProxyRoute(probe.ProtocolHTTP, proxy.Listener.Addr().String())

	checker, err := NewChecker(config.Config{ExitIPCheck: true, IPProvidersDirect: directProviderURLs, IPProvidersTunnel: tunnelProviderURLs}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}

	directResult := checker.check(context.Background(), DirectRoute())
	if directResult.Outcome != OutcomeFound || directResult.ExitIP != exitIP {
		t.Errorf("direct check = %v %v, want %v %v", directResult.Outcome, directResult.ExitIP, OutcomeFound, exitIP)
	}
	if len(proxyTargets) != 0 {
		t.Errorf("the direct check went through the proxy to %v", proxyTargets)
	}
	directRequestsBeforeProxyCheck := directRequestCount.Load()

	proxyResult := checker.check(context.Background(), proxyRoute)
	if proxyResult.Outcome != OutcomeFound || proxyResult.ExitIP != otherIP {
		t.Errorf("proxy check = %v %v, want %v %v", proxyResult.Outcome, proxyResult.ExitIP, OutcomeFound, otherIP)
	}
	if directRequestCount.Load() != directRequestsBeforeProxyCheck {
		t.Error("the proxy check asked a direct provider")
	}
	proxyMutex.Lock()
	defer proxyMutex.Unlock()
	if len(proxyTargets) != 2 {
		t.Errorf("proxy received %d requests, want 2: %v", len(proxyTargets), proxyTargets)
	}
	for _, target := range proxyTargets {
		if !slices.ContainsFunc(tunnelProviderURLs, func(tunnelURL *url.URL) bool { return tunnelURL.String() == target }) {
			t.Errorf("proxy received a request for %q, which isn't a tunnel provider", target)
		}
	}
}

func TestRunChecksEachRouteAtRandomTimesOneAtATime(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		const askDuration = 2 * time.Second
		checker := newTestChecker(t, testConfig())
		var asksInProgress atomic.Int32
		checker.askProvider = func(context.Context, Route, *url.URL) netip.Addr {
			if asksInProgress.Add(1) > 1 {
				t.Error("two providers were asked at the same time")
			}
			defer asksInProgress.Add(-1)
			time.Sleep(askDuration)
			return exitIP
		}
		routes := []Route{DirectRoute(), proxyRouteA, proxyRouteB}
		start := time.Now()
		ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
		defer cancel()

		var results []Result
		checker.Run(ctx, nil, func() []Route { return routes }, func(result Result) { results = append(results, result) })

		longestCheck := 2 * askDuration
		longestWaitForOthers := time.Duration(len(routes)-1) * (gapBetweenChecks + longestCheck)
		for index := 1; index < len(results); index++ {
			if gap := results[index].CheckedAt.Sub(results[index-1].CheckedAt); gap < gapBetweenChecks {
				t.Errorf("check %d started %v after the one before, want at least %v", index, gap, gapBetweenChecks)
			}
		}
		for _, route := range routes {
			checkTimes := checkTimesFor(results, route)
			if len(checkTimes) == 0 {
				t.Fatalf("route %+v was never checked", route)
			}
			if firstWait := checkTimes[0].Sub(start); firstWait > longestWaitForOthers {
				t.Errorf("route %+v was first checked %v after Run started, want at most %v", route, firstWait, longestWaitForOthers)
			}

			shortest, longest := tunnelIntervalShortest, tunnelIntervalLongest
			if route == DirectRoute() {
				shortest, longest = directIntervalShortest, directIntervalLongest
			}
			for index := 1; index < len(checkTimes); index++ {
				if interval := checkTimes[index].Sub(checkTimes[index-1]); interval < shortest || interval > longest+longestCheck+longestWaitForOthers {
					t.Errorf("route %+v was checked again after %v, want %v to %v", route, interval, shortest, longest)
				}
			}
		}
		for _, result := range results {
			if result.Outcome != OutcomeFound || result.ExitIP != exitIP {
				t.Errorf("result = %+v, want exit IP %v found", result, exitIP)
			}
		}
	})
}

func TestRunPicksEachIntervalAtRandom(t *testing.T) {
	tests := []struct {
		route             Route
		shortest, longest time.Duration
	}{
		{DirectRoute(), directIntervalShortest, directIntervalLongest},
		{proxyRouteA, tunnelIntervalShortest, tunnelIntervalLongest},
	}
	for _, test := range tests {
		synctest.Test(t, func(t *testing.T) {
			checker := newTestChecker(t, testConfig())
			checker.askProvider = func(context.Context, Route, *url.URL) netip.Addr { return exitIP }
			ctx, cancel := context.WithTimeout(context.Background(), 24*time.Hour)
			defer cancel()

			var checkTimes []time.Time
			checker.Run(ctx, nil, func() []Route { return []Route{test.route} }, func(result Result) { checkTimes = append(checkTimes, result.CheckedAt) })

			intervals := map[time.Duration]bool{}
			for index := 1; index < len(checkTimes); index++ {
				interval := checkTimes[index].Sub(checkTimes[index-1])
				intervals[interval] = true
				if interval < test.shortest || interval > test.longest {
					t.Errorf("route %+v was checked again after %v, want %v to %v", test.route, interval, test.shortest, test.longest)
				}
			}
			if len(intervals) < 2 {
				t.Errorf("route %+v was checked at the same interval every time: %v", test.route, intervals)
			}
		})
	}
}

func TestRunFollowsTheRouteList(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checker := newTestChecker(t, testConfig())
		checker.askProvider = func(context.Context, Route, *url.URL) netip.Addr { return exitIP }
		start := time.Now()
		const routeChange = 30*time.Minute + 30*time.Second
		var routesMutex sync.Mutex
		routes := []Route{DirectRoute(), proxyRouteA}
		go func() {
			time.Sleep(routeChange)
			routesMutex.Lock()
			defer routesMutex.Unlock()
			routes = []Route{DirectRoute(), proxyRouteB}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Hour)
		defer cancel()

		var results []Result
		checker.Run(ctx, nil,
			func() []Route {
				routesMutex.Lock()
				defer routesMutex.Unlock()
				return slices.Clone(routes)
			},
			func(result Result) { results = append(results, result) },
		)

		for _, checkTime := range checkTimesFor(results, proxyRouteA) {
			if checkTime.Sub(start) > routeChange {
				t.Errorf("removed route was checked %v after Run started, after it was removed at %v", checkTime.Sub(start), routeChange)
			}
		}
		addedRouteChecks := checkTimesFor(results, proxyRouteB)
		if len(addedRouteChecks) == 0 {
			t.Fatal("added route was never checked")
		}
		if firstWait := addedRouteChecks[0].Sub(start) - routeChange; firstWait > routeRefreshInterval+gapBetweenChecks {
			t.Errorf("added route was first checked %v after it was added, want at most %v", firstWait, routeRefreshInterval+gapBetweenChecks)
		}
	})
}

func TestRunKeepsTheNextCheckOfARouteThatLeavesAndReturns(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checker := newTestChecker(t, testConfig())
		checker.askProvider = func(context.Context, Route, *url.URL) netip.Addr { return exitIP }
		start := time.Now()
		var routesMutex sync.Mutex
		routes := []Route{proxyRouteA}
		go func() {
			for range 6 {
				time.Sleep(90 * time.Second)
				routesMutex.Lock()
				if len(routes) == 0 {
					routes = []Route{proxyRouteA}
				} else {
					routes = nil
				}
				routesMutex.Unlock()
			}
		}()
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()

		var results []Result
		checker.Run(ctx, nil,
			func() []Route {
				routesMutex.Lock()
				defer routesMutex.Unlock()
				return slices.Clone(routes)
			},
			func(result Result) { results = append(results, result) },
		)

		checkTimes := checkTimesFor(results, proxyRouteA)
		if len(checkTimes) < 2 {
			t.Fatalf("route was checked at %v, want a first check and a later one", checkTimes)
		}
		for index := 1; index < len(checkTimes); index++ {
			if interval := checkTimes[index].Sub(checkTimes[index-1]); interval < tunnelIntervalShortest {
				t.Errorf("route was checked %v after its check at %v into the run, want at least %v between checks however often it leaves the list", interval, checkTimes[index-1].Sub(start), tunnelIntervalShortest)
			}
		}
	})
}

func TestRunWaitsOutTheIntervalSinceEachRoutesLastCheck(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		checker := newTestChecker(t, testConfig())
		checker.askProvider = func(context.Context, Route, *url.URL) netip.Addr { return exitIP }
		start := time.Now()
		lastCheckTimes := map[netip.AddrPort]time.Time{
			DirectRoute().ProxyEndpoint(): start.Add(-5 * time.Minute),
			proxyRouteA.ProxyEndpoint():   start.Add(-20 * time.Minute),
		}
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()

		var results []Result
		checker.Run(ctx, lastCheckTimes, func() []Route { return []Route{DirectRoute(), proxyRouteA} }, func(result Result) { results = append(results, result) })

		directChecks := checkTimesFor(results, DirectRoute())
		if len(directChecks) == 0 || directChecks[0].Sub(start) < directIntervalShortest-5*time.Minute {
			t.Errorf("direct route checked %v after Run started, want its first check at least %v after its last one", directChecks, directIntervalShortest)
		}
		if proxyChecks := checkTimesFor(results, proxyRouteA); len(proxyChecks) == 0 || proxyChecks[0] != start {
			t.Errorf("proxy route checked at %v, want it checked as soon as Run started, since its last check was longer ago than its interval", proxyChecks)
		}
	})
}

func TestRunOffSwitchChecksNothing(t *testing.T) {
	checker, err := NewChecker(config.Config{ExitIPCheck: false}, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}
	checker.askProvider = func(context.Context, Route, *url.URL) netip.Addr {
		t.Error("a provider was asked with checks off")
		return exitIP
	}

	synctest.Test(t, func(t *testing.T) {
		ctx, cancel := context.WithTimeout(context.Background(), time.Hour)
		defer cancel()
		checker.Run(ctx, nil,
			func() []Route {
				t.Error("Run listed routes with checks off")
				return []Route{DirectRoute()}
			},
			func(Result) { t.Error("Run recorded a result with checks off") },
		)
	})
}

func TestNewCheckerNeedsBothProviderListsWhenOn(t *testing.T) {
	providerURLs := []*url.URL{{Scheme: "https", Host: "provider.example", Path: "/"}}
	for _, settings := range []config.Config{
		{ExitIPCheck: true, IPProvidersTunnel: providerURLs},
		{ExitIPCheck: true, IPProvidersDirect: providerURLs},
	} {
		if _, err := NewChecker(settings, slog.New(slog.DiscardHandler)); err == nil {
			t.Errorf("NewChecker(%+v) succeeded, want an error", settings)
		}
	}
}

func mustProxyRoute(protocol probe.Protocol, endpoint string) Route {
	route, err := ProxyRoute(protocol, netip.MustParseAddrPort(endpoint))
	if err != nil {
		panic(err)
	}
	return route
}

func newTestChecker(t *testing.T, settings config.Config) *Checker {
	t.Helper()
	checker, err := NewChecker(settings, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("NewChecker: %v", err)
	}
	return checker
}

func testConfig() config.Config {
	return config.Config{
		ExitIPCheck: true,
		IPProvidersDirect: []*url.URL{
			{Scheme: "https", Host: "direct-0.example", Path: "/"},
			{Scheme: "https", Host: "direct-1.example", Path: "/"},
			{Scheme: "https", Host: "direct-2.example", Path: "/"},
		},
		IPProvidersTunnel: []*url.URL{
			{Scheme: "https", Host: "tunnel-0.example", Path: "/"},
			{Scheme: "https", Host: "tunnel-1.example", Path: "/"},
			{Scheme: "https", Host: "tunnel-2.example", Path: "/"},
		},
	}
}

func checkTimesFor(results []Result, route Route) []time.Time {
	var checkTimes []time.Time
	for _, result := range results {
		if result.Route == route {
			checkTimes = append(checkTimes, result.CheckedAt)
		}
	}
	return checkTimes
}
