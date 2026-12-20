package api

import (
	"net/http"
	"net/netip"
	"time"

	"github.com/desruc/wayout/internal/aggregate"
	"github.com/desruc/wayout/internal/store"
)

const flowDestinationsPerSource = 10

type flows struct {
	From       time.Time       `json:"from"`
	To         time.Time       `json:"to"`
	Host       hostFlows       `json:"host"`
	Containers []containerFlow `json:"containers"`
}

type hostFlows struct {
	Destinations      []destination     `json:"destinations"`
	OtherDestinations otherDestinations `json:"other_destinations"`
}

type containerFlow struct {
	Name              string            `json:"name"`
	Route             containerRoute    `json:"route"`
	Destinations      []destination     `json:"destinations"`
	OtherDestinations otherDestinations `json:"other_destinations"`
}

type otherDestinations struct {
	Destinations      int `json:"destinations"`
	ConnectionMinutes int `json:"connection_minutes"`
}

func (endpoints endpoints) serveFlows(writer http.ResponseWriter, request *http.Request) {
	requestedRange, err := endpoints.requestedRange(request)
	if err != nil {
		endpoints.writeError(writer, http.StatusBadRequest, err.Error())
		return
	}

	latestRoutes, err := endpoints.store.LatestRoutes(request.Context(), requestedRange.from, requestedRange.to)
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}
	proxyEndpoints := map[string]netip.AddrPort{}
	for _, route := range latestRoutes {
		if route.ProxyAddress.IsValid() {
			proxyEndpoints[route.ContainerName] = route.ProxyAddress
		}
	}
	destinationSummaries, err := endpoints.store.SummariseDestinations(request.Context(), requestedRange.from, requestedRange.to, flowDestinationsPerSource, proxyEndpoints)
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}
	summariesByContainer := map[string]store.DestinationSummary{}
	for _, destinationSummary := range destinationSummaries {
		summariesByContainer[destinationSummary.ContainerName] = destinationSummary
	}

	hostSummary := summariesByContainer[aggregate.HostContainerName]
	response := flows{
		From:       requestedRange.from,
		To:         requestedRange.to,
		Host:       hostFlows{Destinations: endpoints.newDestinations(hostSummary.TopDestinations), OtherDestinations: newOtherDestinations(hostSummary)},
		Containers: make([]containerFlow, 0, len(latestRoutes)),
	}
	for _, route := range latestRoutes {
		summary := summariesByContainer[route.ContainerName]
		response.Containers = append(response.Containers, containerFlow{
			Name:              route.ContainerName,
			Route:             newContainerRoute(route.RouteSnapshot),
			Destinations:      endpoints.newDestinations(summary.TopDestinations),
			OtherDestinations: newOtherDestinations(summary),
		})
	}
	endpoints.writeJSON(writer, http.StatusOK, response)
}

func newOtherDestinations(summary store.DestinationSummary) otherDestinations {
	others := otherDestinations{Destinations: summary.DestinationCount - len(summary.TopDestinations), ConnectionMinutes: summary.ConnectionMinutes}
	for _, topDestination := range summary.TopDestinations {
		others.ConnectionMinutes -= topDestination.ConnectionCount
	}
	return others
}
