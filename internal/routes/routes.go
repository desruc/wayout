package routes

import (
	"maps"
	"net/netip"
	"slices"

	"github.com/desruc/wayout/internal/aggregate"
	"github.com/desruc/wayout/internal/attribution"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/exitip"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/probe"
	"github.com/desruc/wayout/internal/store"
)

type Route struct {
	Container  string
	Namespace  inventory.Namespace
	Kind       Kind
	Proxy      *ProxyEndpoint
	ProxyHints []string
	Bypasses   []attribution.Connection
}

type Kind string

const (
	Direct        Kind = "direct"
	VPN           Kind = "vpn"
	Proxy         Kind = "proxy"
	PossibleProxy Kind = "possible_proxy"
)

type ProxyEndpoint struct {
	Container string
	Endpoint  netip.AddrPort
	Probe     probe.Result
}

func ProbeCandidates(connections []attribution.Connection) []netip.AddrPort {
	var candidates []netip.AddrPort
	for _, connection := range connections {
		if connection.Direction == attribution.IncomingFromContainer && connection.Protocol == conntrack.ProtocolTCP && !slices.Contains(candidates, connection.Original.Destination) {
			candidates = append(candidates, connection.Original.Destination)
		}
	}
	slices.SortFunc(candidates, netip.AddrPort.Compare)
	return candidates
}

func Classify(containerInventory inventory.Inventory, connections []attribution.Connection, probeResults map[netip.AddrPort]probe.Result, rememberedProxies []store.RememberedProxy) []Route {
	usableProxies := map[string]ProxyEndpoint{}
	for _, rememberedProxy := range rememberedProxies {
		if probeResults[rememberedProxy.ProxyAddress].Verdict != probe.VerdictNotProxy && slices.ContainsFunc(containerInventory.Containers, func(container inventory.Container) bool {
			return container.Name == rememberedProxy.ProxyContainerName && container.IsVPN() && slices.Contains(slices.Collect(maps.Values(container.Addresses)), rememberedProxy.ProxyAddress.Addr())
		}) {
			usableProxies[rememberedProxy.ClientContainerName] = ProxyEndpoint{Container: rememberedProxy.ProxyContainerName, Endpoint: rememberedProxy.ProxyAddress, Probe: probe.Result{Verdict: probe.VerdictNotVerified}}
		}
	}

	ownNamespaceRoutes := map[string]Route{}
	for _, container := range containerInventory.Containers {
		if container.Namespace.Kind != inventory.SharedNamespace {
			ownNamespaceRoutes[container.Name] = namespaceRoute(container, connections, probeResults, usableProxies)
		}
	}

	routes := make([]Route, 0, len(containerInventory.Containers))
	for _, container := range containerInventory.Containers {
		route := ownNamespaceRoutes[container.Name]
		if container.Namespace.Kind == inventory.SharedNamespace {
			route = ownNamespaceRoutes[container.Namespace.Owner]
		}
		route.Container = container.Name
		route.Namespace = container.Namespace
		route.ProxyHints = container.ProxyEnvironment.ProxyURLs()
		routes = append(routes, route)
	}
	return routes
}

func ExitIPRoutes(routes []Route) ([]exitip.Route, error) {
	exitIPRoutes := []exitip.Route{exitip.DirectRoute()}
	for _, route := range routes {
		if route.Kind != Proxy || route.Proxy.Probe.Verdict != probe.VerdictProxy {
			continue
		}
		exitIPRoute, err := exitip.ProxyRoute(route.Proxy.Probe.Protocol, route.Proxy.Endpoint)
		if err != nil {
			return nil, err
		}
		if !slices.Contains(exitIPRoutes, exitIPRoute) {
			exitIPRoutes = append(exitIPRoutes, exitIPRoute)
		}
	}
	return exitIPRoutes, nil
}

func Snapshots(classifiedRoutes []Route) ([]store.RouteSnapshot, error) {
	snapshots := make([]store.RouteSnapshot, 0, len(classifiedRoutes))
	for _, route := range classifiedRoutes {
		snapshot := store.RouteSnapshot{ContainerName: route.Container, Kind: string(route.Kind)}
		if route.Proxy != nil {
			snapshot.ProxyAddress, snapshot.ProxyContainerName = route.Proxy.Endpoint, route.Proxy.Container
		}
		if route.Kind == Proxy && route.Proxy.Probe.Verdict != probe.VerdictNotVerified {
			verdict, err := route.Proxy.Probe.Verdict.MarshalText()
			if err != nil {
				return nil, err
			}
			snapshot.ProxyVerdict = string(verdict)
		}
		if route.Namespace.Kind == inventory.SharedNamespace {
			snapshot = store.RouteSnapshot{ContainerName: route.Container, Kind: sharedNamespaceSnapshotKind, NamespaceContainerName: route.Namespace.Owner}
		}
		if route.Namespace.Kind == inventory.HostNamespace {
			snapshot = store.RouteSnapshot{ContainerName: route.Container, Kind: sharedNamespaceSnapshotKind, NamespaceContainerName: aggregate.HostContainerName}
		}
		snapshots = append(snapshots, snapshot)
	}
	return snapshots, nil
}

const sharedNamespaceSnapshotKind = "shared_namespace"

func namespaceRoute(container inventory.Container, connections []attribution.Connection, probeResults map[netip.AddrPort]probe.Result, rememberedProxies map[string]ProxyEndpoint) Route {
	switch {
	case container.Namespace.Kind == inventory.HostNamespace:
		return Route{Kind: Direct}
	case container.IsVPN():
		return Route{Kind: VPN}
	}
	kind, proxy := proxyUse(container.Namespace, connections, probeResults, rememberedProxies)
	if proxy == nil {
		return Route{Kind: kind}
	}
	return Route{Kind: kind, Proxy: proxy, Bypasses: bypasses(container.Namespace, connections)}
}

func proxyUse(client inventory.Namespace, connections []attribution.Connection, probeResults map[netip.AddrPort]probe.Result, rememberedProxies map[string]ProxyEndpoint) (Kind, *ProxyEndpoint) {
	candidates := map[Kind][]ProxyEndpoint{}
	for _, connection := range connections {
		if connection.Direction != attribution.IncomingFromContainer || connection.Client != client || connection.Protocol != conntrack.ProtocolTCP {
			continue
		}
		proxy := ProxyEndpoint{Container: connection.Namespace.Owner, Endpoint: connection.Original.Destination, Probe: probeResults[connection.Original.Destination]}
		switch proxy.Probe.Verdict {
		case probe.VerdictProxy, probe.VerdictProxyNeedsPassword, probe.VerdictProxyCheckFailed:
			candidates[Proxy] = append(candidates[Proxy], proxy)
		case probe.VerdictNotProxy:
		default:
			proxy.Probe = probe.Result{Verdict: probe.VerdictNotVerified}
			candidates[PossibleProxy] = append(candidates[PossibleProxy], proxy)
		}
	}

	if rememberedProxy, remembered := rememberedProxies[client.Owner]; remembered && len(candidates[Proxy]) == 0 {
		return Proxy, &rememberedProxy
	}
	for _, kind := range []Kind{Proxy, PossibleProxy} {
		if len(candidates[kind]) > 0 {
			chosen := slices.MinFunc(candidates[kind], func(a, b ProxyEndpoint) int { return a.Endpoint.Compare(b.Endpoint) })
			return kind, &chosen
		}
	}
	return Direct, nil
}

func bypasses(namespace inventory.Namespace, connections []attribution.Connection) []attribution.Connection {
	var bypassConnections []attribution.Connection
	for _, connection := range connections {
		if connection.Namespace == namespace && connection.Direction == attribution.Outgoing && connection.DestinationClass == attribution.Public {
			bypassConnections = append(bypassConnections, connection)
		}
	}
	return bypassConnections
}
