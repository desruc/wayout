package collector

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/netip"
	"os"
	"slices"
	"sync"
	"time"

	"github.com/desruc/wayout/internal/aggregate"
	"github.com/desruc/wayout/internal/attribution"
	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/exitip"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/probe"
	"github.com/desruc/wayout/internal/procfs"
	"github.com/desruc/wayout/internal/routes"
	"github.com/desruc/wayout/internal/store"
)

const (
	sampleInterval    = 10 * time.Second
	sampleOffset      = 5 * time.Second
	routeWindow       = 15 * time.Minute
	retentionInterval = 24 * time.Hour
	hostPID           = 1
)

type Collector struct {
	retention         time.Duration
	logger            *slog.Logger
	startingInventory inventory.Inventory
	readInventory     func(context.Context) (inventory.Inventory, error)
	sampler           Sampler
	prober            prober
	runExitIPChecks   func(ctx context.Context, lastCheckTimesByProxyEndpoint map[netip.AddrPort]time.Time, listRoutes func() []exitip.Route, recordResult func(exitip.Result))
}

type Picture struct {
	TakenAt      time.Time
	Inventory    inventory.Inventory
	Routes       []routes.Route
	Destinations []store.Destination
	ExitIPChecks []store.ExitIPCheck
}

func New(ctx context.Context, settings config.Config, logger *slog.Logger) (*Collector, error) {
	hostConntrackPath, err := procfs.NetFilePath(settings.ProcRoot, hostPID, procfs.ConntrackFile)
	if err != nil {
		return nil, err
	}
	if _, err := os.Stat(hostConntrackPath); err != nil {
		return nil, fmt.Errorf("can't read the host's connection table, so Wayout would see no connections; check that WAYOUT_PROC_ROOT is the host's /proc and that the kernel lists connections in /proc/<pid>/net/nf_conntrack: %w", err)
	}
	prober, err := probe.NewProber(settings)
	if err != nil {
		return nil, err
	}
	checker, err := exitip.NewChecker(settings, logger)
	if err != nil {
		return nil, err
	}

	dockerClient := docker.NewClient(settings.Docker)
	collector := &Collector{
		retention: settings.Retention,
		logger:    logger,
		readInventory: func(ctx context.Context) (inventory.Inventory, error) {
			return inventory.Read(ctx, dockerClient, settings.ProcRoot, logger)
		},
		sampler:         procSampler{procRoot: settings.ProcRoot, logger: logger},
		prober:          prober,
		runExitIPChecks: checker.Run,
	}
	collector.startingInventory, err = collector.readStartingInventory(ctx)
	if err != nil {
		return nil, err
	}
	return collector, nil
}

func (collector *Collector) Run(ctx context.Context, database *store.Store) error {
	return collector.newCollection(database).run(ctx)
}

func (collector *Collector) Look(ctx context.Context, database *store.Store) (Picture, error) {
	return collector.newCollection(database).look(ctx)
}

type prober interface {
	Probe(ctx context.Context, endpoint netip.AddrPort) (probe.Result, error)
}

type collection struct {
	*Collector
	store             *store.Store
	inventory         inventory.Inventory
	aggregator        *aggregate.Aggregator
	recentConnections map[attribution.Connection]time.Time
	loggedRoutes      map[string]loggedRoute
	probesRequested   chan struct{}

	sharedMutex             sync.Mutex
	requestedProbeEndpoints []netip.AddrPort
	probeResults            map[netip.AddrPort]probe.Result
	exitIPRoutes            []exitip.Route
}

type loggedRoute struct {
	kind           routes.Kind
	proxyContainer string
	proxyEndpoint  netip.AddrPort
	namespace      inventory.Namespace
}

func (collector *Collector) newCollection(database *store.Store) *collection {
	return &collection{
		Collector:         collector,
		store:             database,
		inventory:         collector.startingInventory,
		aggregator:        aggregate.New(),
		recentConnections: map[attribution.Connection]time.Time{},
		loggedRoutes:      map[string]loggedRoute{},
		probesRequested:   make(chan struct{}, 1),
		probeResults:      map[netip.AddrPort]probe.Result{},
	}
}

func (collection *collection) run(ctx context.Context) error {
	lastExitIPChecks, err := collection.store.LatestExitIPChecks(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
	lastExitIPCheckTimes := map[netip.AddrPort]time.Time{}
	for _, check := range lastExitIPChecks {
		lastExitIPCheckTimes[check.ProxyAddress] = check.CheckedAt
	}
	collection.logger.Info("started collecting", "containers", len(collection.inventory.Containers))
	collection.publishExitIPRoutes(collection.classify(nil))

	writeContext := context.WithoutCancel(ctx)
	var workers sync.WaitGroup
	workers.Go(func() { collection.probeRequestedEndpoints(ctx) })
	workers.Go(func() {
		collection.runExitIPChecks(ctx, lastExitIPCheckTimes, collection.listExitIPRoutes, func(result exitip.Result) { collection.recordExitIPCheck(writeContext, result) })
	})
	workers.Go(func() { collection.deleteExpiredHistoryDaily(ctx) })

	var currentMinute time.Time
	for {
		select {
		case <-ctx.Done():
			workers.Wait()
			collection.finishMinute(writeContext, currentMinute, collection.aggregator.TakeAllMinutes())
			collection.logger.Info("stopped collecting")
			return nil
		case <-time.After(time.Until(nextSampleTime(time.Now()))):
		}

		now := time.Now()
		if minute := now.Truncate(time.Minute); minute != currentMinute {
			if !currentMinute.IsZero() {
				collection.finishMinute(writeContext, currentMinute, collection.aggregator.TakeCompletedMinutes(now))
				if err := collection.refreshInventory(ctx); err != nil && ctx.Err() == nil {
					collection.logger.Warn("kept the last list of containers, because refreshing it failed", "error", err)
				}
			}
			currentMinute = minute
		}
		collection.sample()
	}
}

func (collection *collection) look(ctx context.Context) (Picture, error) {
	sample, err := collection.sampler.Sample(collection.inventory)
	if err != nil {
		return Picture{}, err
	}
	collection.addSample(sample)
	for _, endpoint := range routes.ProbeCandidates(collection.recentConnectionList()) {
		result, err := collection.prober.Probe(ctx, endpoint)
		if err != nil {
			return Picture{}, err
		}
		collection.setProbeResult(endpoint, result)
	}
	exitIPChecks, err := collection.store.LatestExitIPChecks(ctx)
	if err != nil {
		return Picture{}, err
	}

	var destinations []store.Destination
	for _, minute := range collection.aggregator.TakeAllMinutes() {
		destinations = append(destinations, minute.Destinations...)
	}
	return Picture{
		TakenAt:      sample.Time,
		Inventory:    collection.inventory,
		Routes:       collection.classify(nil),
		Destinations: destinations,
		ExitIPChecks: exitIPChecks,
	}, nil
}

func nextSampleTime(now time.Time) time.Time {
	next := now.Truncate(sampleInterval).Add(sampleOffset)
	if !next.After(now) {
		next = next.Add(sampleInterval)
	}
	return next
}

func (collector *Collector) readStartingInventory(ctx context.Context) (inventory.Inventory, error) {
	containerInventory, err := collector.readInventory(ctx)
	if err != nil {
		return inventory.Inventory{}, fmt.Errorf("read the running containers: %w", err)
	}
	if len(containerInventory.UnreadableContainers) > 0 && !slices.ContainsFunc(containerInventory.Containers, func(container inventory.Container) bool {
		return container.Namespace.Kind != inventory.HostNamespace
	}) {
		return inventory.Inventory{}, errors.New("can't read the network files of any running container under WAYOUT_PROC_ROOT, so Wayout would see only the host; run Wayout with --pid=host, and check that WAYOUT_PROC_ROOT is the host's /proc")
	}
	collector.logUnreadableContainers(containerInventory)
	return containerInventory, nil
}

func (collection *collection) refreshInventory(ctx context.Context) error {
	containerInventory, err := collection.readInventory(ctx)
	if err != nil {
		return fmt.Errorf("read the running containers: %w", err)
	}
	collection.logUnreadableContainers(containerInventory)
	collection.inventory = containerInventory
	return nil
}

func (collector *Collector) logUnreadableContainers(containerInventory inventory.Inventory) {
	for _, container := range containerInventory.UnreadableContainers {
		collector.logger.Warn("skipped a container that stopped while Wayout read it", "container", container.Name, "pid", container.PID)
	}
}

func (collection *collection) sample() {
	sample, err := collection.sampler.Sample(collection.inventory)
	if err != nil {
		collection.logger.Error("skipped a sample, because reading it failed", "error", err)
		return
	}
	collection.addSample(sample)
	collection.requestProbes(routes.ProbeCandidates(collection.recentConnectionList()))
}

func (collection *collection) addSample(sample aggregate.Sample) {
	collection.aggregator.Add(sample)
	for _, connection := range sample.Connections {
		collection.recentConnections[connection] = sample.Time
	}
	maps.DeleteFunc(collection.recentConnections, func(_ attribution.Connection, lastSeen time.Time) bool {
		return sample.Time.Sub(lastSeen) > routeWindow
	})
}

func (collection *collection) recentConnectionList() []attribution.Connection {
	return slices.Collect(maps.Keys(collection.recentConnections))
}

func (collection *collection) finishMinute(ctx context.Context, minute time.Time, completedMinutes []store.Minute) {
	var classifiedRoutes []routes.Route
	if !minute.IsZero() {
		rememberedProxies, err := collection.store.RememberedProxies(ctx, minute)
		if err != nil {
			collection.logger.Error("lost a minute of routes, because reading the proxies used before failed", "minute", minute, "error", err)
		} else {
			classifiedRoutes = collection.classify(rememberedProxies)
			completedMinutes = collection.withRoutes(completedMinutes, minute, classifiedRoutes)
		}
	}
	for _, completedMinute := range completedMinutes {
		if err := collection.store.WriteMinute(ctx, completedMinute); err != nil {
			collection.logger.Error("lost a minute of routes, traffic and connections, because writing it failed", "minute", completedMinute.Start, "error", err)
		}
	}
	if classifiedRoutes == nil {
		return
	}
	collection.logRouteChanges(classifiedRoutes)
	collection.publishExitIPRoutes(classifiedRoutes)
}

func (collection *collection) withRoutes(completedMinutes []store.Minute, minute time.Time, classifiedRoutes []routes.Route) []store.Minute {
	routeSnapshots, err := routes.Snapshots(classifiedRoutes)
	if err != nil {
		collection.logger.Error("lost a minute of routes, because listing them failed", "minute", minute, "error", err)
		return completedMinutes
	}
	minuteIndex := slices.IndexFunc(completedMinutes, func(completedMinute store.Minute) bool { return completedMinute.Start.Equal(minute) })
	if minuteIndex < 0 {
		completedMinutes, minuteIndex = append(completedMinutes, store.Minute{Start: minute}), len(completedMinutes)
	}
	completedMinutes[minuteIndex].Routes = routeSnapshots
	return completedMinutes
}

func (collection *collection) classify(rememberedProxies []store.RememberedProxy) []routes.Route {
	collection.sharedMutex.Lock()
	probeResults := maps.Clone(collection.probeResults)
	collection.sharedMutex.Unlock()
	return routes.Classify(collection.inventory, collection.recentConnectionList(), probeResults, rememberedProxies)
}

func (collection *collection) logRouteChanges(classifiedRoutes []routes.Route) {
	for _, route := range classifiedRoutes {
		current := loggedRoute{kind: route.Kind, namespace: route.Namespace}
		attributes := []any{"container", route.Container, "route", route.Kind}
		if route.Proxy != nil {
			current.proxyContainer, current.proxyEndpoint = route.Proxy.Container, route.Proxy.Endpoint
			attributes = append(attributes, "proxy_container", route.Proxy.Container, "proxy_port", route.Proxy.Endpoint.Port())
		}
		if route.Namespace.Kind == inventory.SharedNamespace {
			attributes = append(attributes, "shares_namespace_of", route.Namespace.Owner)
		}
		if previous, logged := collection.loggedRoutes[route.Container]; logged && previous == current {
			continue
		}
		collection.loggedRoutes[route.Container] = current
		collection.logger.Info("container route", attributes...)
	}
}

func (collection *collection) publishExitIPRoutes(classifiedRoutes []routes.Route) {
	exitIPRoutes, err := routes.ExitIPRoutes(classifiedRoutes)
	if err != nil {
		collection.logger.Error("kept the last routes for exit-IP checks, because listing them failed", "error", err)
		return
	}
	collection.sharedMutex.Lock()
	defer collection.sharedMutex.Unlock()
	collection.exitIPRoutes = exitIPRoutes
}

func (collection *collection) listExitIPRoutes() []exitip.Route {
	collection.sharedMutex.Lock()
	defer collection.sharedMutex.Unlock()
	return slices.Clone(collection.exitIPRoutes)
}

func (collection *collection) recordExitIPCheck(ctx context.Context, result exitip.Result) {
	check := store.ExitIPCheck{CheckedAt: result.CheckedAt, ProxyAddress: result.Route.ProxyEndpoint(), ExitAddress: result.ExitIP}
	if err := collection.store.WriteExitIPCheck(ctx, check); err != nil {
		collection.logger.Error("lost an exit-IP check, because writing it failed", "error", err)
	}
}

func (collection *collection) requestProbes(endpoints []netip.AddrPort) {
	collection.sharedMutex.Lock()
	collection.requestedProbeEndpoints = endpoints
	collection.sharedMutex.Unlock()
	select {
	case collection.probesRequested <- struct{}{}:
	default:
	}
}

func (collection *collection) probeRequestedEndpoints(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-collection.probesRequested:
		}

		collection.sharedMutex.Lock()
		endpoints := collection.requestedProbeEndpoints
		collection.sharedMutex.Unlock()
		for _, endpoint := range endpoints {
			result, err := collection.prober.Probe(ctx, endpoint)
			if err != nil {
				return
			}
			collection.setProbeResult(endpoint, result)
		}

		collection.sharedMutex.Lock()
		maps.DeleteFunc(collection.probeResults, func(endpoint netip.AddrPort, _ probe.Result) bool {
			return !slices.Contains(endpoints, endpoint)
		})
		collection.sharedMutex.Unlock()
	}
}

func (collection *collection) setProbeResult(endpoint netip.AddrPort, result probe.Result) {
	collection.sharedMutex.Lock()
	defer collection.sharedMutex.Unlock()
	collection.probeResults[endpoint] = result
}

func (collection *collection) deleteExpiredHistoryDaily(ctx context.Context) {
	for {
		collection.deleteExpiredHistory(ctx)
		select {
		case <-ctx.Done():
			return
		case <-time.After(retentionInterval):
		}
	}
}

func (collection *collection) deleteExpiredHistory(ctx context.Context) {
	if err := collection.store.DeleteBefore(ctx, time.Now().Add(-collection.retention)); err != nil {
		if ctx.Err() == nil {
			collection.logger.Error("couldn't delete history older than WAYOUT_RETENTION", "error", err)
		}
		return
	}
	databaseBytes, err := collection.store.Size()
	if err != nil {
		collection.logger.Error("couldn't measure the database", "error", err)
		return
	}
	collection.logger.Info("deleted history older than WAYOUT_RETENTION", "database_bytes", databaseBytes)
}
