package api

import (
	"net/http"
	"net/netip"
	"time"

	"github.com/desruc/wayout/internal/aggregate"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/store"
)

const (
	defaultRange          = 24 * time.Hour
	topDestinationsPerRow = 5
)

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
	Container string         `json:"container,omitempty"`
	Endpoint  netip.AddrPort `json:"endpoint"`
}

type destination struct {
	Protocol          conntrack.Protocol `json:"protocol"`
	Destination       netip.AddrPort     `json:"destination"`
	ConnectionMinutes int                `json:"connection_minutes"`
}

func (endpoints endpoints) serveContainers(writer http.ResponseWriter, request *http.Request) {
	to := endpoints.now().UTC().Truncate(time.Minute)
	from := to.Add(-defaultRange)

	latestRoutes, err := endpoints.store.LatestRoutes(request.Context(), from, to)
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}
	topDestinations, err := endpoints.store.TopDestinations(request.Context(), from, to, topDestinationsPerRow)
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}
	bypassDestinationCounts, err := endpoints.store.BypassDestinationCounts(request.Context(), from, to)
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}

	destinationsByContainer := map[string][]destination{}
	for _, topDestination := range topDestinations {
		destinationsByContainer[topDestination.ContainerName] = append(destinationsByContainer[topDestination.ContainerName], destination{
			Protocol:          topDestination.Protocol,
			Destination:       topDestination.Address,
			ConnectionMinutes: topDestination.ConnectionCount,
		})
	}

	response := containerRows{
		From:       from,
		To:         to,
		Host:       hostRow{TopDestinations: append([]destination{}, destinationsByContainer[aggregate.HostContainerName]...)},
		Containers: make([]containerRow, 0, len(latestRoutes)),
	}
	for _, route := range latestRoutes {
		response.Containers = append(response.Containers, containerRow{
			Name:               route.ContainerName,
			LastSeenAt:         route.ObservedAt,
			Route:              newContainerRoute(route.RouteSnapshot),
			BypassDestinations: bypassDestinationCounts[route.ContainerName],
			TopDestinations:    append([]destination{}, destinationsByContainer[route.ContainerName]...),
		})
	}
	endpoints.writeJSON(writer, http.StatusOK, response)
}

func newContainerRoute(routeSnapshot store.RouteSnapshot) containerRoute {
	if routeSnapshot.NamespaceContainerName == aggregate.HostContainerName {
		return containerRoute{Kind: "host_network"}
	}
	route := containerRoute{Kind: routeSnapshot.Kind, NamespaceContainer: routeSnapshot.NamespaceContainerName}
	if routeSnapshot.ProxyAddress.IsValid() {
		route.Proxy = &routeProxy{Container: routeSnapshot.ProxyContainerName, Endpoint: routeSnapshot.ProxyAddress}
	}
	return route
}
