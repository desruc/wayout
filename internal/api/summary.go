package api

import (
	"net/http"
	"net/netip"
	"slices"
	"time"

	"github.com/desruc/wayout/internal/store"
)

type summary struct {
	UpdatedAt     time.Time      `json:"updated_at,omitzero"`
	DatabaseBytes int64          `json:"database_bytes"`
	Routes        []summaryRoute `json:"routes"`
}

type summaryRoute struct {
	Kind      string         `json:"kind"`
	Container string         `json:"container,omitempty"`
	Proxies   []summaryProxy `json:"proxies,omitempty"`
	Status    exitIPStatus   `json:"status"`
	ExitIP    netip.Addr     `json:"exit_ip,omitzero"`
	CheckedAt time.Time      `json:"checked_at,omitzero"`
}

type summaryProxy struct {
	Endpoint netip.AddrPort `json:"endpoint"`
	Verified bool           `json:"verified"`
}

type exitIPStatus string

const (
	exitIPChecked    exitIPStatus = "checked"
	exitIPFailed     exitIPStatus = "failed"
	exitIPPending    exitIPStatus = "pending"
	exitIPNotChecked exitIPStatus = "not_checked"
	exitIPChecksOff  exitIPStatus = "off"
)

func (endpoints endpoints) serveSummary(writer http.ResponseWriter, request *http.Request) {
	currentRoutes, err := endpoints.store.CurrentRoutes(request.Context())
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}
	exitIPChecks, err := endpoints.store.LatestExitIPChecks(request.Context())
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}
	databaseBytes, err := endpoints.store.Size()
	if err != nil {
		endpoints.writeReadError(writer, err)
		return
	}

	response := summary{DatabaseBytes: databaseBytes, Routes: endpoints.summaryRoutes(currentRoutes, exitIPChecks)}
	if len(currentRoutes) > 0 {
		response.UpdatedAt = currentRoutes[0].ObservedAt
	}
	endpoints.writeJSON(writer, http.StatusOK, response)
}

func (endpoints endpoints) summaryRoutes(currentRoutes []store.ObservedRoute, exitIPChecks []store.ExitIPCheck) []summaryRoute {
	checksByProxyAddress := map[netip.AddrPort]store.ExitIPCheck{}
	for _, check := range exitIPChecks {
		checksByProxyAddress[check.ProxyAddress] = check
	}
	directCheck, directChecked := checksByProxyAddress[netip.AddrPort{}]
	summaryRoutes := []summaryRoute{endpoints.withExitIP(summaryRoute{Kind: "direct"}, true, directCheck, directChecked)}

	proxiesByContainer := map[string][]summaryProxy{}
	for _, route := range currentRoutes {
		if route.ProxyContainerName == "" {
			continue
		}
		proxies := proxiesByContainer[route.ProxyContainerName]
		index := slices.IndexFunc(proxies, func(proxy summaryProxy) bool { return proxy.Endpoint == route.ProxyAddress })
		if index == -1 {
			proxies = append(proxies, summaryProxy{Endpoint: route.ProxyAddress})
			index = len(proxies) - 1
		}
		proxies[index].Verified = proxies[index].Verified || route.Kind == "proxy"
		proxiesByContainer[route.ProxyContainerName] = proxies
	}

	for _, route := range currentRoutes {
		if route.Kind != "vpn" {
			continue
		}
		proxies := proxiesByContainer[route.ContainerName]
		slices.SortFunc(proxies, func(a, b summaryProxy) int { return a.Endpoint.Compare(b.Endpoint) })
		var latestCheck store.ExitIPCheck
		var checked, checkable bool
		for _, proxy := range proxies {
			check, proxyChecked := checksByProxyAddress[proxy.Endpoint]
			checkable = checkable || proxy.Verified
			if proxy.Verified && proxyChecked && check.CheckedAt.After(latestCheck.CheckedAt) {
				latestCheck, checked = check, true
			}
		}
		summaryRoutes = append(summaryRoutes, endpoints.withExitIP(summaryRoute{Kind: "vpn", Container: route.ContainerName, Proxies: proxies}, checkable, latestCheck, checked))
	}
	return summaryRoutes
}

func (endpoints endpoints) withExitIP(route summaryRoute, checkable bool, check store.ExitIPCheck, checked bool) summaryRoute {
	switch {
	case !endpoints.exitIPCheck:
		route.Status = exitIPChecksOff
	case !checkable:
		route.Status = exitIPNotChecked
	case !checked:
		route.Status = exitIPPending
	case !check.ExitAddress.IsValid():
		route.Status, route.CheckedAt = exitIPFailed, check.CheckedAt
	default:
		route.Status, route.ExitIP, route.CheckedAt = exitIPChecked, check.ExitAddress, check.CheckedAt
	}
	return route
}
