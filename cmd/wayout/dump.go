package main

import (
	"cmp"
	"net/netip"
	"slices"
	"time"

	"github.com/desruc/wayout/internal/collector"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/probe"
	"github.com/desruc/wayout/internal/routes"
)

type dump struct {
	TakenAt      time.Time         `json:"taken_at"`
	Containers   []dumpContainer   `json:"containers"`
	ExitIPs      []dumpExitIP      `json:"exit_ips"`
	Destinations []dumpDestination `json:"destinations"`
}

type dumpContainer struct {
	Name        string                `json:"name"`
	NetworkMode string                `json:"network_mode"`
	PID         int                   `json:"pid"`
	Namespace   dumpNamespace         `json:"namespace"`
	Addresses   map[string]netip.Addr `json:"addresses"`
	Interfaces  []string              `json:"interfaces,omitempty"`
	VPN         bool                  `json:"vpn"`
	Route       dumpRoute             `json:"route"`
}

type dumpNamespace struct {
	Kind  inventory.NamespaceKind `json:"kind"`
	Owner string                  `json:"owner,omitempty"`
}

type dumpRoute struct {
	Kind       routes.Kind       `json:"kind"`
	Proxy      *dumpProxy        `json:"proxy,omitempty"`
	ProxyHints []string          `json:"proxy_hints,omitempty"`
	Bypasses   []dumpDestination `json:"bypasses,omitempty"`
}

type dumpProxy struct {
	Container string         `json:"container"`
	Endpoint  netip.AddrPort `json:"endpoint"`
	Verdict   probe.Verdict  `json:"verdict"`
	Protocol  probe.Protocol `json:"protocol,omitempty"`
	ExitIP    netip.Addr     `json:"exit_ip,omitzero"`
}

type dumpExitIP struct {
	Route     string         `json:"route"`
	Proxy     netip.AddrPort `json:"proxy,omitzero"`
	CheckedAt time.Time      `json:"checked_at"`
	ExitIP    netip.Addr     `json:"exit_ip,omitzero"`
}

type dumpDestination struct {
	Container   string             `json:"container,omitempty"`
	Protocol    conntrack.Protocol `json:"protocol"`
	Destination netip.AddrPort     `json:"destination"`
	Connections int                `json:"connections"`
}

func newDump(picture collector.Picture) dump {
	routesByContainer := map[string]routes.Route{}
	for _, route := range picture.Routes {
		routesByContainer[route.Container] = route
	}

	pictureDump := dump{TakenAt: picture.TakenAt.UTC(), Containers: []dumpContainer{}, ExitIPs: []dumpExitIP{}, Destinations: []dumpDestination{}}
	for _, container := range picture.Inventory.Containers {
		pictureDump.Containers = append(pictureDump.Containers, dumpContainer{
			Name:        container.Name,
			NetworkMode: container.NetworkMode,
			PID:         container.PID,
			Namespace:   dumpNamespace{Kind: container.Namespace.Kind, Owner: container.Namespace.Owner},
			Addresses:   container.Addresses,
			Interfaces:  container.Interfaces,
			VPN:         container.IsVPN(),
			Route:       newDumpRoute(routesByContainer[container.Name]),
		})
	}
	for _, check := range picture.ExitIPChecks {
		route := "direct"
		if check.ProxyAddress.IsValid() {
			route = "proxy"
		}
		pictureDump.ExitIPs = append(pictureDump.ExitIPs, dumpExitIP{Route: route, Proxy: check.ProxyAddress, CheckedAt: check.CheckedAt, ExitIP: check.ExitAddress})
	}
	for _, destination := range picture.Destinations {
		pictureDump.Destinations = append(pictureDump.Destinations, dumpDestination{
			Container:   destination.ContainerName,
			Protocol:    destination.Protocol,
			Destination: destination.Address,
			Connections: destination.ConnectionCount,
		})
	}
	return pictureDump
}

func newDumpRoute(route routes.Route) dumpRoute {
	routeDump := dumpRoute{Kind: route.Kind, ProxyHints: route.ProxyHints}
	if route.Proxy != nil {
		routeDump.Proxy = &dumpProxy{
			Container: route.Proxy.Container,
			Endpoint:  route.Proxy.Endpoint,
			Verdict:   route.Proxy.Probe.Verdict,
			Protocol:  route.Proxy.Probe.Protocol,
			ExitIP:    route.Proxy.Probe.ExitIP,
		}
	}
	for _, bypass := range route.Bypasses {
		index := slices.IndexFunc(routeDump.Bypasses, func(listed dumpDestination) bool {
			return listed.Protocol == bypass.Protocol && listed.Destination == bypass.Original.Destination
		})
		if index == -1 {
			routeDump.Bypasses = append(routeDump.Bypasses, dumpDestination{Protocol: bypass.Protocol, Destination: bypass.Original.Destination})
			index = len(routeDump.Bypasses) - 1
		}
		routeDump.Bypasses[index].Connections++
	}
	slices.SortFunc(routeDump.Bypasses, func(a, b dumpDestination) int {
		return cmp.Or(cmp.Compare(a.Protocol, b.Protocol), a.Destination.Compare(b.Destination))
	})
	return routeDump
}
