package exitip

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math/rand/v2"
	"net/netip"
	"net/url"
	"slices"
	"time"

	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/ipecho"
	"github.com/desruc/wayout/internal/probe"
)

const (
	tunnelIntervalShortest = 8 * time.Minute
	tunnelIntervalLongest  = 12 * time.Minute
	directIntervalShortest = 25 * time.Minute
	directIntervalLongest  = 35 * time.Minute
	gapBetweenChecks       = time.Minute
	routeRefreshInterval   = time.Minute
	attemptTimeout         = 10 * time.Second
)

type Route struct {
	proxyProtocol probe.Protocol
	proxyEndpoint netip.AddrPort
}

func DirectRoute() Route {
	return Route{}
}

func ProxyRoute(protocol probe.Protocol, endpoint netip.AddrPort) (Route, error) {
	if protocol != probe.ProtocolHTTP && protocol != probe.ProtocolSOCKS5 {
		return Route{}, fmt.Errorf("proxy protocol %q is neither %s nor %s", protocol, probe.ProtocolHTTP, probe.ProtocolSOCKS5)
	}
	if !endpoint.IsValid() {
		return Route{}, errors.New("proxy endpoint is not a valid address and port")
	}
	return Route{proxyProtocol: protocol, proxyEndpoint: endpoint}, nil
}

func (route Route) ProxyEndpoint() netip.AddrPort {
	return route.proxyEndpoint
}

type Outcome int

const (
	OutcomeFound Outcome = iota + 1
	OutcomeNoMajority
	OutcomeFailed
)

type Result struct {
	Route     Route
	CheckedAt time.Time
	Outcome   Outcome
	ExitIP    netip.Addr
}

type Checker struct {
	enabled            bool
	directProviderURLs []*url.URL
	tunnelProviderURLs []*url.URL
	logger             *slog.Logger
	askProvider        func(ctx context.Context, route Route, providerURL *url.URL) netip.Addr
}

func NewChecker(settings config.Config, logger *slog.Logger) (*Checker, error) {
	if settings.ExitIPCheck && (len(settings.IPProvidersDirect) == 0 || len(settings.IPProvidersTunnel) == 0) {
		return nil, errors.New("exit-IP checks are on but the direct or tunnel IP provider list is empty")
	}
	return &Checker{
		enabled:            settings.ExitIPCheck,
		directProviderURLs: settings.IPProvidersDirect,
		tunnelProviderURLs: settings.IPProvidersTunnel,
		logger:             logger,
		askProvider:        askProviderOverNetwork,
	}, nil
}

func (checker *Checker) Run(ctx context.Context, lastCheckTimesByProxyEndpoint map[netip.AddrPort]time.Time, listRoutes func() []Route, recordResult func(Result)) {
	if !checker.enabled {
		return
	}

	dueTimes := map[Route]time.Time{}
	var earliestNextStart time.Time
	for {
		now := time.Now()
		currentRoutes := listRoutes()
		for route, dueTime := range dueTimes {
			if !slices.Contains(currentRoutes, route) && !dueTime.After(now) {
				delete(dueTimes, route)
			}
		}
		for _, route := range currentRoutes {
			if _, known := dueTimes[route]; !known {
				dueTime := lastCheckTimesByProxyEndpoint[route.proxyEndpoint].Add(randomInterval(route))
				if dueTime.Before(now) {
					dueTime = now
				}
				dueTimes[route] = dueTime
			}
		}

		nextRoute, nextStart, found := earliestDue(dueTimes, currentRoutes)
		if earliestNextStart.After(nextStart) {
			nextStart = earliestNextStart
		}
		if !found || nextStart.After(now) {
			wait := routeRefreshInterval
			if found {
				wait = min(wait, nextStart.Sub(now))
			}
			select {
			case <-ctx.Done():
				return
			case <-time.After(wait):
			}
			continue
		}

		result := checker.check(ctx, nextRoute)
		if ctx.Err() != nil {
			return
		}
		checker.logUnknownExitIP(result)
		recordResult(result)

		finishedAt := time.Now()
		dueTimes[nextRoute] = finishedAt.Add(randomInterval(nextRoute))
		earliestNextStart = finishedAt.Add(gapBetweenChecks)
	}
}

func earliestDue(dueTimes map[Route]time.Time, currentRoutes []Route) (Route, time.Time, bool) {
	var earliestRoute Route
	var earliestTime time.Time
	found := false
	for _, route := range currentRoutes {
		if dueTime := dueTimes[route]; !found || dueTime.Before(earliestTime) {
			earliestRoute, earliestTime, found = route, dueTime, true
		}
	}
	return earliestRoute, earliestTime, found
}

func randomInterval(route Route) time.Duration {
	if route == DirectRoute() {
		return directIntervalShortest + rand.N(directIntervalLongest-directIntervalShortest)
	}
	return tunnelIntervalShortest + rand.N(tunnelIntervalLongest-tunnelIntervalShortest)
}

func (checker *Checker) check(ctx context.Context, route Route) Result {
	providerURLs := checker.tunnelProviderURLs
	if route == DirectRoute() {
		providerURLs = checker.directProviderURLs
	}
	majority := len(providerURLs)/2 + 1

	result := Result{Route: route, CheckedAt: time.Now(), Outcome: OutcomeFailed}
	answerCounts := map[netip.Addr]int{}
	answeredCount := 0
	for _, providerIndex := range rand.Perm(len(providerURLs)) {
		address := checker.askProvider(ctx, route, providerURLs[providerIndex])
		if !address.IsValid() {
			continue
		}
		answeredCount++
		answerCounts[address]++
		if answerCounts[address] >= majority {
			result.Outcome = OutcomeFound
			result.ExitIP = address
			return result
		}
	}
	if answeredCount >= majority {
		result.Outcome = OutcomeNoMajority
	}
	return result
}

func (checker *Checker) logUnknownExitIP(result Result) {
	routeAttributes := []any{"route", "direct"}
	if result.Route != DirectRoute() {
		routeAttributes = []any{"route", "proxy", "proxy_endpoint", result.Route.proxyEndpoint}
	}
	switch result.Outcome {
	case OutcomeNoMajority:
		checker.logger.Warn("exit-IP check got answers, but not enough of the IP providers agree", routeAttributes...)
	case OutcomeFailed:
		checker.logger.Warn("exit-IP check failed, because too few IP providers answered", routeAttributes...)
	}
}

func askProviderOverNetwork(ctx context.Context, route Route, providerURL *url.URL) netip.Addr {
	ctx, cancel := context.WithTimeout(ctx, attemptTimeout)
	defer cancel()

	transport := ipecho.NewDirectTransport(nil)
	if route != DirectRoute() {
		proxyURL := &url.URL{Scheme: string(route.proxyProtocol), Host: route.proxyEndpoint.String()}
		transport = ipecho.NewProxyTransport(proxyURL, nil)
	}
	return ipecho.Fetch(ctx, transport, providerURL).Address
}
