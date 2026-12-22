package api

import (
	"net/http"
	"net/netip"
	"time"

	"github.com/desruc/wayout/internal/aggregate"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/store"
)

const topDestinationsPerRow = 5

type containerRows struct {
	From       time.Time      `json:"from"`
	To         time.Time      `json:"to"`
	Host       hostRow        `json:"host"`
	Containers []containerRow `json:"containers"`
}

type hostRow struct {
	TopDestinations []destination `json:"top_destinations"`
}

type containerRow struct {
	Name               string         `json:"name"`
	LastSeenAt         time.Time      `json:"last_seen_at"`
	Route              containerRoute `json:"route"`
	BypassDestinations int            `json:"bypass_destinations"`
	TopDestinations    []destination  `json:"top_destinations"`
}

type containerRoute struct {
	Kind               string      `json:"kind"`
	NamespaceContainer string      `json:"namespace_container,omitempty"`
	Proxy              *routeProxy `json:"proxy,omitempty"`
}

type routeProxy struct {
	Container  string         `json:"container,omitempty"`
	Endpoint   netip.AddrPort `json:"endpoint"`
	LastUsedAt time.Time      `json:"last_used_at,omitzero"`
}

type destination struct {
	Protocol          conntrack.Protocol `json:"protocol"`
	Destination       netip.AddrPort     `json:"destination"`
	NetworkOwner      *networkOwner      `json:"network_owner,omitempty"`
	ConnectionMinutes int                `json:"connection_minutes"`
}

type networkOwner struct {
	ASNumber uint32 `json:"as_number"`
	Name     string `json:"name"`
}

func (endpoints endpoints) serveContainers(writer http.ResponseWriter, request *http.Request) {
	requestedRange, err := endpoints.requestedRange(request)
	if err != nil {
		endpoints.writeError(writer, http.StatusBadRequest, err.Error())
		return
	}
	from, to := requestedRange.from, requestedRange.to

	latestRoutes, err := endpoints.store.LatestRoutes(request.Context(), from, to)
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}
	destinationSummaries, err := endpoints.store.SummariseDestinations(request.Context(), from, to, topDestinationsPerRow, nil)
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}

	summariesByContainer := map[string]store.DestinationSummary{}
	for _, destinationSummary := range destinationSummaries {
		summariesByContainer[destinationSummary.ContainerName] = destinationSummary
	}

	response := containerRows{
		From:       from,
		To:         to,
		Host:       hostRow{TopDestinations: endpoints.newDestinations(summariesByContainer[aggregate.HostContainerName].TopDestinations)},
		Containers: make([]containerRow, 0, len(latestRoutes)),
	}
	for _, route := range latestRoutes {
		response.Containers = append(response.Containers, containerRow{
			Name:               route.ContainerName,
			LastSeenAt:         route.ObservedAt,
			Route:              newContainerRoute(route),
			BypassDestinations: summariesByContainer[route.ContainerName].BypassDestinations,
			TopDestinations:    endpoints.newDestinations(summariesByContainer[route.ContainerName].TopDestinations),
		})
	}
	endpoints.writeJSON(writer, http.StatusOK, response)
}

func newContainerRoute(observedRoute store.ObservedRoute) containerRoute {
	if observedRoute.NamespaceContainerName == aggregate.HostContainerName {
		return containerRoute{Kind: "host_network"}
	}
	route := containerRoute{Kind: observedRoute.Kind, NamespaceContainer: observedRoute.NamespaceContainerName}
	if observedRoute.ProxyAddress.IsValid() {
		route.Proxy = &routeProxy{Container: observedRoute.ProxyContainerName, Endpoint: observedRoute.ProxyAddress, LastUsedAt: observedRoute.ProxyLastUsedAt}
	}
	return route
}

func (endpoints endpoints) newDestinations(storedDestinations []store.Destination) []destination {
	destinations := make([]destination, 0, len(storedDestinations))
	for _, storedDestination := range storedDestinations {
		newDestination := destination{
			Protocol:          storedDestination.Protocol,
			Destination:       storedDestination.Address,
			ConnectionMinutes: storedDestination.ConnectionCount,
		}
		if owner, found := endpoints.networkOwners.NetworkOwner(storedDestination.Address.Addr()); found {
			newDestination.NetworkOwner = &networkOwner{ASNumber: owner.ASNumber, Name: owner.Name}
		}
		destinations = append(destinations, newDestination)
	}
	return destinations
}
