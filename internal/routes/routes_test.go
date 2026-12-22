package routes

import (
	"context"
	"log/slog"
	"net/netip"
	"path/filepath"
	"reflect"
	"slices"
	"testing"

	"github.com/desruc/wayout/internal/attribution"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/exitip"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/probe"
	"github.com/desruc/wayout/internal/snapshot/snapshottest"
	"github.com/desruc/wayout/internal/store"
)

const fixtureFolder = "../../testdata/snapshots/server-1"

func TestClassifyFixture(t *testing.T) {
	fixture := fixtureInventory(t)
	connections, err := attribution.Read(filepath.Join(fixtureFolder, "proc"), fixture, discardLogger)
	if err != nil {
		t.Fatalf("attribution.Read: %v", err)
	}

	proxyEndpoint := netip.MustParseAddrPort("172.18.0.3:1050")
	if candidates := ProbeCandidates(connections); !slices.Equal(candidates, []netip.AddrPort{proxyEndpoint}) {
		t.Fatalf("ProbeCandidates = %v, want only vpn-1's %v, the one endpoint other containers use", candidates, proxyEndpoint)
	}

	proxyResult := probe.Result{Verdict: probe.VerdictProxy, Protocol: probe.ProtocolHTTP, ExitIP: netip.MustParseAddr("192.0.2.200")}
	tests := []struct {
		name         string
		probeResults map[netip.AddrPort]probe.Result
		wantKind     Kind
		wantProbe    probe.Result
	}{
		{"probe answered", map[netip.AddrPort]probe.Result{proxyEndpoint: proxyResult}, Proxy, proxyResult},
		{"probe hasn't answered", nil, PossibleProxy, probe.Result{Verdict: probe.VerdictNotVerified}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			kinds := map[string]Kind{}
			for _, route := range Classify(fixture, connections, test.probeResults, nil) {
				kinds[route.Container] = route.Kind
				if len(route.Bypasses) > 0 {
					t.Errorf("%s has bypasses %+v, want none in the fixture", route.Container, route.Bypasses)
				}
				wantProxy := &ProxyEndpoint{Container: "vpn-1", Endpoint: proxyEndpoint, Probe: test.wantProbe}
				if route.Kind == test.wantKind && !reflect.DeepEqual(route.Proxy, wantProxy) {
					t.Errorf("%s uses proxy %+v, want %+v", route.Container, route.Proxy, wantProxy)
				}
			}

			wantKinds := map[string]Kind{}
			for _, container := range fixture.Containers {
				wantKinds[container.Name] = Direct
			}
			wantKinds["vpn-1"] = VPN
			for _, clientName := range []string{"app-6", "app-14", "app-18"} {
				wantKinds[clientName] = test.wantKind
			}
			if !reflect.DeepEqual(kinds, wantKinds) {
				t.Errorf("route kinds = %v, want %v", kinds, wantKinds)
			}
		})
	}
}

func TestClassify(t *testing.T) {
	proxyResult := probe.Result{Verdict: probe.VerdictProxy, Protocol: probe.ProtocolHTTP, ExitIP: netip.MustParseAddr("192.0.2.200")}
	tests := []struct {
		name          string
		containerName string
		connections   []attribution.Connection
		probeResults  map[netip.AddrPort]probe.Result
		wantKind      Kind
		wantProxy     *ProxyEndpoint
	}{
		{
			name:          "container that uses no proxy",
			containerName: "app-1",
			connections:   []attribution.Connection{outgoing(clientContainer.Namespace, "198.51.100.30:443", attribution.Public)},
			wantKind:      Direct,
		},
		{
			name:          "VPN container",
			containerName: "vpn-1",
			wantKind:      VPN,
		},
		{
			name:          "container sharing the VPN container's namespace",
			containerName: "app-3",
			wantKind:      VPN,
		},
		{
			name:          "host-network container",
			containerName: "app-4",
			wantKind:      Direct,
		},
		{
			name:          "container using a verified proxy",
			containerName: "app-1",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8888")},
			probeResults:  map[netip.AddrPort]probe.Result{netip.MustParseAddrPort("172.18.0.3:8888"): proxyResult},
			wantKind:      Proxy,
			wantProxy:     &ProxyEndpoint{Container: "vpn-1", Endpoint: netip.MustParseAddrPort("172.18.0.3:8888"), Probe: proxyResult},
		},
		{
			name:          "container sharing a proxy client's namespace",
			containerName: "app-2",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8888")},
			probeResults:  map[netip.AddrPort]probe.Result{netip.MustParseAddrPort("172.18.0.3:8888"): proxyResult},
			wantKind:      Proxy,
			wantProxy:     &ProxyEndpoint{Container: "vpn-1", Endpoint: netip.MustParseAddrPort("172.18.0.3:8888"), Probe: proxyResult},
		},
		{
			name:          "container using a proxy that needs a password",
			containerName: "app-1",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:1080")},
			probeResults:  map[netip.AddrPort]probe.Result{netip.MustParseAddrPort("172.18.0.3:1080"): {Verdict: probe.VerdictProxyNeedsPassword, Protocol: probe.ProtocolSOCKS5}},
			wantKind:      Proxy,
			wantProxy:     &ProxyEndpoint{Container: "vpn-1", Endpoint: netip.MustParseAddrPort("172.18.0.3:1080"), Probe: probe.Result{Verdict: probe.VerdictProxyNeedsPassword, Protocol: probe.ProtocolSOCKS5}},
		},
		{
			name:          "probing switched off",
			containerName: "app-1",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8888")},
			probeResults:  map[netip.AddrPort]probe.Result{netip.MustParseAddrPort("172.18.0.3:8888"): {Verdict: probe.VerdictNotVerified}},
			wantKind:      PossibleProxy,
			wantProxy:     &ProxyEndpoint{Container: "vpn-1", Endpoint: netip.MustParseAddrPort("172.18.0.3:8888"), Probe: probe.Result{Verdict: probe.VerdictNotVerified}},
		},
		{
			name:          "probe that hasn't answered yet",
			containerName: "app-1",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8888")},
			wantKind:      PossibleProxy,
			wantProxy:     &ProxyEndpoint{Container: "vpn-1", Endpoint: netip.MustParseAddrPort("172.18.0.3:8888"), Probe: probe.Result{Verdict: probe.VerdictNotVerified}},
		},
		{
			name:          "container using only a VPN container's port that isn't a proxy",
			containerName: "app-1",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8080")},
			probeResults:  map[netip.AddrPort]probe.Result{netip.MustParseAddrPort("172.18.0.3:8080"): {Verdict: probe.VerdictNotProxy}},
			wantKind:      Direct,
		},
		{
			name:          "container sending UDP to a VPN container",
			containerName: "app-1",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolUDP, "172.18.0.3:53")},
			wantKind:      Direct,
		},
		{
			name:          "verified proxy chosen over an unverified one",
			containerName: "app-1",
			connections: []attribution.Connection{
				incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8888"),
				incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:1080"),
				incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8080"),
			},
			probeResults: map[netip.AddrPort]probe.Result{
				netip.MustParseAddrPort("172.18.0.3:8888"): proxyResult,
				netip.MustParseAddrPort("172.18.0.3:8080"): {Verdict: probe.VerdictNotProxy},
			},
			wantKind:  Proxy,
			wantProxy: &ProxyEndpoint{Container: "vpn-1", Endpoint: netip.MustParseAddrPort("172.18.0.3:8888"), Probe: proxyResult},
		},
		{
			name:          "another container's proxy use",
			containerName: "app-5",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8888")},
			probeResults:  map[netip.AddrPort]probe.Result{netip.MustParseAddrPort("172.18.0.3:8888"): proxyResult},
			wantKind:      Direct,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			route := findRoute(t, Classify(testInventory, test.connections, test.probeResults, nil), test.containerName)
			if route.Kind != test.wantKind || !reflect.DeepEqual(route.Proxy, test.wantProxy) {
				t.Errorf("route = %s via %+v, want %s via %+v", route.Kind, route.Proxy, test.wantKind, test.wantProxy)
			}
		})
	}
}

func TestClassifyFallsBackToARememberedProxy(t *testing.T) {
	rememberedEndpoint, otherEndpoint := netip.MustParseAddrPort("172.18.0.3:8888"), netip.MustParseAddrPort("172.18.0.3:1080")
	rememberedProxies := []store.RememberedProxy{
		{ClientContainerName: "app-1", ProxyContainerName: "vpn-1", ProxyAddress: rememberedEndpoint},
		{ClientContainerName: "app-3", ProxyContainerName: "vpn-1", ProxyAddress: rememberedEndpoint},
		{ClientContainerName: "app-4", ProxyContainerName: "vpn-1", ProxyAddress: rememberedEndpoint},
	}
	idleProxy := &ProxyEndpoint{Container: "vpn-1", Endpoint: rememberedEndpoint, Probe: probe.Result{Verdict: probe.VerdictNotVerified}}
	proxyResult := probe.Result{Verdict: probe.VerdictProxy, Protocol: probe.ProtocolHTTP}
	recreatedVPNContainer := vpnContainer
	recreatedVPNContainer.Addresses = map[string]netip.Addr{"network-1": netip.MustParseAddr("172.18.0.9")}
	otherVPNContainer := vpnContainer
	otherVPNContainer.Name, otherVPNContainer.Namespace.Owner = "vpn-2", "vpn-2"

	tests := []struct {
		name          string
		containerName string
		containers    []inventory.Container
		connections   []attribution.Connection
		probeResults  map[netip.AddrPort]probe.Result
		wantKind      Kind
		wantProxy     *ProxyEndpoint
	}{
		{name: "idle client", containerName: "app-1", wantKind: Proxy, wantProxy: idleProxy},
		{name: "container sharing an idle client's namespace", containerName: "app-2", wantKind: Proxy, wantProxy: idleProxy},
		{name: "container that moved into the VPN's namespace", containerName: "app-3", wantKind: VPN},
		{name: "container that moved onto the host's network", containerName: "app-4", wantKind: Direct},
		{name: "proxy container removed", containerName: "app-1", containers: []inventory.Container{clientContainer}, wantKind: Direct},
		{name: "proxy container recreated with another address", containerName: "app-1", containers: []inventory.Container{recreatedVPNContainer, clientContainer}, wantKind: Direct},
		{name: "proxy container's address taken by another VPN container", containerName: "app-1", containers: []inventory.Container{otherVPNContainer, clientContainer}, wantKind: Direct},
		{
			name:          "client that moved to another verified proxy",
			containerName: "app-1",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, otherEndpoint.String())},
			probeResults:  map[netip.AddrPort]probe.Result{otherEndpoint: proxyResult},
			wantKind:      Proxy,
			wantProxy:     &ProxyEndpoint{Container: "vpn-1", Endpoint: otherEndpoint, Probe: proxyResult},
		},
		{
			name:          "client also using a possible proxy",
			containerName: "app-1",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, otherEndpoint.String())},
			wantKind:      Proxy,
			wantProxy:     idleProxy,
		},
		{
			name:          "endpoint that a probe now says isn't a proxy",
			containerName: "app-1",
			connections:   []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, rememberedEndpoint.String())},
			probeResults:  map[netip.AddrPort]probe.Result{rememberedEndpoint: {Verdict: probe.VerdictNotProxy}},
			wantKind:      Direct,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			containerInventory := testInventory
			if test.containers != nil {
				containerInventory.Containers = test.containers
			}
			route := findRoute(t, Classify(containerInventory, test.connections, test.probeResults, rememberedProxies), test.containerName)
			if route.Kind != test.wantKind || !reflect.DeepEqual(route.Proxy, test.wantProxy) {
				t.Errorf("route = %s via %+v, want %s via %+v", route.Kind, route.Proxy, test.wantKind, test.wantProxy)
			}
		})
	}
}

func TestClassifyKeepsProxyEnvironmentAsHints(t *testing.T) {
	container := clientContainer
	container.ProxyEnvironment = docker.ProxyEnvironment{HTTPProxy: "http://172.18.0.3:8888", HTTPSProxy: "http://172.18.0.3:8888"}

	route := findRoute(t, Classify(inventory.Inventory{Containers: []inventory.Container{vpnContainer, container}}, nil, nil, nil), "app-1")
	if route.Kind != Direct || !slices.Equal(route.ProxyHints, []string{"http://172.18.0.3:8888"}) {
		t.Errorf("route = %s with hints %v, want direct with hints [http://172.18.0.3:8888]: an environment variable alone doesn't show the container uses the proxy", route.Kind, route.ProxyHints)
	}
}

func TestClassifyBypasses(t *testing.T) {
	publicConnection := outgoing(clientContainer.Namespace, "198.51.100.30:443", attribution.Public)
	connections := []attribution.Connection{
		incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8888"),
		outgoing(clientContainer.Namespace, "172.18.0.3:8888", attribution.SameHost),
		publicConnection,
		outgoing(clientContainer.Namespace, "192.168.1.1:53", attribution.Private),
		outgoing(clientContainer.Namespace, "192.168.1.20:445", attribution.Private),
		outgoing(clientContainer.Namespace, "172.18.0.6:5432", attribution.SameHost),
		outgoing(vpnContainer.Namespace, "198.51.100.1:1194", attribution.Public),
		outgoing(directContainer.Namespace, "198.51.100.31:443", attribution.Public),
	}

	tests := []struct {
		name         string
		probeResults map[netip.AddrPort]probe.Result
	}{
		{"verified proxy", map[netip.AddrPort]probe.Result{netip.MustParseAddrPort("172.18.0.3:8888"): {Verdict: probe.VerdictProxy, Protocol: probe.ProtocolHTTP}}},
		{"possible proxy", nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			routes := Classify(testInventory, connections, test.probeResults, nil)
			for _, route := range routes {
				var wantBypasses []attribution.Connection
				if route.Container == "app-1" || route.Container == "app-2" {
					wantBypasses = []attribution.Connection{publicConnection}
				}
				if !reflect.DeepEqual(route.Bypasses, wantBypasses) {
					t.Errorf("%s (%s) has bypasses %+v, want %+v: only the proxy client's connections to public addresses bypass the proxy, and app-2 shares its namespace", route.Container, route.Kind, route.Bypasses, wantBypasses)
				}
			}
		})
	}
}

func TestProbeCandidatesAreOnlyEndpointsOtherContainersUse(t *testing.T) {
	connections := []attribution.Connection{
		incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8888"),
		incoming(directContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:8888"),
		incoming(clientContainer.Namespace, conntrack.ProtocolTCP, "172.18.0.3:1080"),
		incoming(clientContainer.Namespace, conntrack.ProtocolUDP, "172.18.0.3:53"),
		outgoing(clientContainer.Namespace, "198.51.100.30:443", attribution.Public),
		outgoing(clientContainer.Namespace, "172.18.0.6:5432", attribution.SameHost),
		outgoing(vpnContainer.Namespace, "198.51.100.1:1194", attribution.Public),
	}

	want := []netip.AddrPort{netip.MustParseAddrPort("172.18.0.3:1080"), netip.MustParseAddrPort("172.18.0.3:8888")}
	if got := ProbeCandidates(connections); !slices.Equal(got, want) {
		t.Errorf("ProbeCandidates = %v, want %v", got, want)
	}
}

func TestExitIPRoutesCheckEachVerifiedProxyOnce(t *testing.T) {
	httpEndpoint := netip.MustParseAddrPort("172.18.0.3:8888")
	socksEndpoint := netip.MustParseAddrPort("172.18.0.3:1080")
	routes := []Route{
		{Container: "app-1", Kind: Proxy, Proxy: &ProxyEndpoint{Container: "vpn-1", Endpoint: httpEndpoint, Probe: probe.Result{Verdict: probe.VerdictProxy, Protocol: probe.ProtocolHTTP}}},
		{Container: "app-2", Kind: Proxy, Proxy: &ProxyEndpoint{Container: "vpn-1", Endpoint: httpEndpoint, Probe: probe.Result{Verdict: probe.VerdictProxy, Protocol: probe.ProtocolHTTP}}},
		{Container: "app-3", Kind: Proxy, Proxy: &ProxyEndpoint{Container: "vpn-1", Endpoint: socksEndpoint, Probe: probe.Result{Verdict: probe.VerdictProxyNeedsPassword, Protocol: probe.ProtocolSOCKS5}}},
		{Container: "app-4", Kind: PossibleProxy, Proxy: &ProxyEndpoint{Container: "vpn-1", Endpoint: socksEndpoint, Probe: probe.Result{Verdict: probe.VerdictNotVerified}}},
		{Container: "app-5", Kind: Direct},
		{Container: "app-6", Kind: Proxy, Proxy: &ProxyEndpoint{Container: "vpn-1", Endpoint: netip.MustParseAddrPort("172.18.0.3:3128"), Probe: probe.Result{Verdict: probe.VerdictNotVerified}}},
		{Container: "vpn-1", Kind: VPN},
	}

	got, err := ExitIPRoutes(routes)
	if err != nil {
		t.Fatalf("ExitIPRoutes: %v", err)
	}
	httpRoute, err := exitip.ProxyRoute(probe.ProtocolHTTP, httpEndpoint)
	if err != nil {
		t.Fatal(err)
	}
	if want := []exitip.Route{exitip.DirectRoute(), httpRoute}; !slices.Equal(got, want) {
		t.Errorf("ExitIPRoutes = %+v, want the direct route and one route through %v", got, httpEndpoint)
	}
}

func TestSnapshotsRecordTheProxyAndTheSharedNamespaceOrHostNetwork(t *testing.T) {
	proxyEndpoint := netip.MustParseAddrPort("172.18.0.3:8888")
	classifiedRoutes := Classify(testInventory, []attribution.Connection{incoming(clientContainer.Namespace, conntrack.ProtocolTCP, proxyEndpoint.String())}, map[netip.AddrPort]probe.Result{
		proxyEndpoint: {Verdict: probe.VerdictProxyNeedsPassword, Protocol: probe.ProtocolHTTP},
	}, nil)

	got, err := Snapshots(classifiedRoutes)
	if err != nil {
		t.Fatalf("Snapshots: %v", err)
	}

	want := []store.RouteSnapshot{
		{ContainerName: "vpn-1", Kind: "vpn"},
		{ContainerName: "app-1", Kind: "proxy", ProxyAddress: proxyEndpoint, ProxyContainerName: "vpn-1", ProxyVerdict: "proxy_needs_password"},
		{ContainerName: "app-2", Kind: "shared_namespace", NamespaceContainerName: "app-1"},
		{ContainerName: "app-3", Kind: "shared_namespace", NamespaceContainerName: "vpn-1"},
		{ContainerName: "app-4", Kind: "shared_namespace", NamespaceContainerName: "(host)"},
		{ContainerName: "app-5", Kind: "direct"},
	}
	if !slices.Equal(got, want) {
		t.Errorf("Snapshots =\n%+v\nwant\n%+v", got, want)
	}
}

var (
	discardLogger = slog.New(slog.DiscardHandler)
	vpnContainer  = inventory.Container{
		Name:       "vpn-1",
		Addresses:  map[string]netip.Addr{"network-1": netip.MustParseAddr("172.18.0.3")},
		Namespace:  inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "vpn-1"},
		Interfaces: []string{"lo", "tunl0", "tun0", "eth0"},
	}
	clientContainer = inventory.Container{
		Name:       "app-1",
		Addresses:  map[string]netip.Addr{"network-1": netip.MustParseAddr("172.18.0.4")},
		Namespace:  inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "app-1"},
		Interfaces: []string{"lo", "tunl0", "eth0"},
	}
	directContainer = inventory.Container{
		Name:       "app-5",
		Addresses:  map[string]netip.Addr{"network-1": netip.MustParseAddr("172.18.0.5")},
		Namespace:  inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "app-5"},
		Interfaces: []string{"lo", "tunl0", "eth0"},
	}
	testInventory = inventory.Inventory{Containers: []inventory.Container{
		vpnContainer,
		clientContainer,
		{Name: "app-2", NetworkMode: "container:app-1", Namespace: inventory.Namespace{Kind: inventory.SharedNamespace, Owner: "app-1"}, Interfaces: clientContainer.Interfaces},
		{Name: "app-3", NetworkMode: "container:vpn-1", Namespace: inventory.Namespace{Kind: inventory.SharedNamespace, Owner: "vpn-1"}, Interfaces: vpnContainer.Interfaces},
		{Name: "app-4", NetworkMode: "host", Namespace: inventory.Namespace{Kind: inventory.HostNamespace}},
		directContainer,
	}}
)

func incoming(client inventory.Namespace, protocol conntrack.Protocol, destination string) attribution.Connection {
	return attribution.Connection{
		Namespace:        vpnContainer.Namespace,
		Direction:        attribution.IncomingFromContainer,
		Client:           client,
		Protocol:         protocol,
		Original:         conntrack.Tuple{Source: netip.MustParseAddrPort("172.18.0.4:40000"), Destination: netip.MustParseAddrPort(destination)},
		DestinationClass: attribution.SameHost,
	}
}

func outgoing(namespace inventory.Namespace, destination string, destinationClass attribution.DestinationClass) attribution.Connection {
	return attribution.Connection{
		Namespace:        namespace,
		Direction:        attribution.Outgoing,
		Protocol:         conntrack.ProtocolTCP,
		Original:         conntrack.Tuple{Source: netip.MustParseAddrPort("172.18.0.4:40000"), Destination: netip.MustParseAddrPort(destination)},
		DestinationClass: destinationClass,
	}
}

func findRoute(t *testing.T, routes []Route, containerName string) Route {
	t.Helper()
	index := slices.IndexFunc(routes, func(route Route) bool { return route.Container == containerName })
	if index == -1 {
		t.Fatalf("routes = %+v, want one for %s", routes, containerName)
	}
	return routes[index]
}

func fixtureInventory(t *testing.T) inventory.Inventory {
	t.Helper()
	dockerClient := docker.NewClient(snapshottest.ServeDocker(t, fixtureFolder))
	fixture, err := inventory.Read(context.Background(), dockerClient, filepath.Join(fixtureFolder, "proc"), discardLogger)
	if err != nil {
		t.Fatalf("inventory.Read: %v", err)
	}
	return fixture
}
