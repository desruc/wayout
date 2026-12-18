package attribution

import (
	"context"
	"errors"
	"io/fs"
	"log/slog"
	"maps"
	"math/rand"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"testing"
	"testing/quick"

	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/inventory"
)

const fixtureFolder = "../../testdata/snapshots/server-1"

func TestReadFixture(t *testing.T) {
	fixture := fixtureInventory(t)
	connections, err := Read(filepath.Join(fixtureFolder, "proc"), fixture, discardLogger)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	vpnNamespace := inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "vpn-1"}
	vpnAddress := netip.MustParseAddr("172.18.0.3")
	clientCounts := map[string]int{}
	var vpnOutgoing, hostConnectionCount, defaultBridgeConnectionCount int
	for _, connection := range connections {
		if connection.Namespace == (inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "app-7"}) && connection.Original.Destination == netip.MustParseAddrPort("192.0.2.6:443") && connection.DestinationClass == Public {
			defaultBridgeConnectionCount++
		}
		switch connection.Namespace {
		case vpnNamespace:
			switch {
			case connection.Direction == IncomingFromContainer && connection.Original.Destination == netip.AddrPortFrom(vpnAddress, 1050):
				clientCounts[connection.Client.Owner]++
			case connection.Direction == Outgoing && connection.Original.Source.Addr() == vpnAddress && connection.Original.Destination == netip.MustParseAddrPort("192.0.2.0:1033"):
				vpnOutgoing++
			default:
				t.Errorf("recorded %+v from the VPN namespace, want only the tunnel connection and incoming connections from other containers", connection)
			}
		case inventory.Namespace{Kind: inventory.HostNamespace}:
			hostConnectionCount++
			if connection.Original.Source.Addr() != netip.MustParseAddr("192.168.1.53") || connection.DestinationClass != Public {
				t.Errorf("recorded %+v for the host, want only the host's own connections to public addresses", connection)
			}
		}
	}

	if want := map[string]int{"app-6": 2, "app-14": 2, "app-18": 2}; !reflect.DeepEqual(clientCounts, want) {
		t.Errorf("connections into the VPN namespace by client = %v, want %v", clientCounts, want)
	}
	if vpnOutgoing != 1 {
		t.Errorf("found %d tunnel connections from the VPN namespace, want 1", vpnOutgoing)
	}
	if defaultBridgeConnectionCount != 1 {
		t.Errorf("found app-7's connection to 192.0.2.6:443 %d times, want once: app-7 is on the default bridge network, so the connection is only in the host's table", defaultBridgeConnectionCount)
	}
	if hostConnectionCount != 9 {
		t.Errorf("found %d host connections, want the 9 the host made to public addresses", hostConnectionCount)
	}
}

func TestAttributeEntry(t *testing.T) {
	tests := []struct {
		name  string
		owner *inventory.Container
		entry conntrack.Entry
		want  *Connection
	}{
		{
			name:  "VPN container's connection to its VPN server",
			owner: &vpnContainer,
			entry: tcpEntry("172.18.0.3:1032", "198.51.100.1:1194", "172.18.0.3:1032"),
			want:  &Connection{Namespace: vpnContainer.Namespace, Direction: Outgoing, DestinationClass: Public},
		},
		{
			name:  "connection inside the tunnel",
			owner: &vpnContainer,
			entry: tcpEntry("10.8.0.2:40000", "198.51.100.20:443", "10.8.0.2:40000"),
		},
		{
			name:  "connection from the internet through the tunnel",
			owner: &vpnContainer,
			entry: tcpEntry("198.51.100.20:50000", "10.8.0.2:6881", "198.51.100.20:50000"),
		},
		{
			name:  "connection from the VPN container's address that it NATs onto the tunnel",
			owner: &vpnContainer,
			entry: tcpEntry("172.18.0.3:40000", "198.51.100.20:443", "10.8.0.2:40000"),
		},
		{
			name:  "container using the VPN container's proxy",
			owner: &vpnContainer,
			entry: tcpEntry("172.18.0.4:40000", "172.18.0.3:8888", "172.18.0.4:40000"),
			want:  &Connection{Namespace: vpnContainer.Namespace, Direction: IncomingFromContainer, Client: appContainer.Namespace, DestinationClass: SameHost},
		},
		{
			name:  "container's connection that the VPN container NATs onto the tunnel",
			owner: &vpnContainer,
			entry: tcpEntry("172.18.0.4:40000", "172.18.0.3:8888", "10.8.0.2:40000"),
		},
		{
			name:  "LAN client on the VPN container's published port",
			owner: &vpnContainer,
			entry: tcpEntry("192.168.1.20:50000", "172.18.0.3:8080", "192.168.1.20:50000"),
		},
		{
			name:  "container's connection to the internet",
			owner: &appContainer,
			entry: tcpEntry("172.18.0.4:40000", "198.51.100.30:443", "172.18.0.4:40000"),
			want:  &Connection{Namespace: appContainer.Namespace, Direction: Outgoing, DestinationClass: Public},
		},
		{
			name:  "container's DNS query to the router",
			owner: &appContainer,
			entry: tcpEntry("172.18.0.4:40000", "192.168.1.1:53", "172.18.0.4:40000"),
			want:  &Connection{Namespace: appContainer.Namespace, Direction: Outgoing, DestinationClass: Private},
		},
		{
			name:  "container's connection to another container",
			owner: &appContainer,
			entry: tcpEntry("172.18.0.4:40000", "172.18.0.3:8888", "172.18.0.4:40000"),
			want:  &Connection{Namespace: appContainer.Namespace, Direction: Outgoing, DestinationClass: SameHost},
		},
		{
			name:  "connection into a container that isn't a VPN container",
			owner: &appContainer,
			entry: tcpEntry("172.18.0.3:40000", "172.18.0.4:80", "172.18.0.3:40000"),
		},
		{
			name:  "loopback connection inside a container",
			owner: &appContainer,
			entry: tcpEntry("127.0.0.1:40000", "127.0.0.11:53", "127.0.0.1:40000"),
		},
		{
			name:  "host's connection to the internet",
			entry: tcpEntry("192.168.1.53:40000", "198.51.100.40:443", "192.168.1.53:40000"),
			want:  &Connection{Namespace: inventory.Namespace{Kind: inventory.HostNamespace}, Direction: Outgoing, DestinationClass: Public},
		},
		{
			name:  "connection a tracking namespace NATed onto its own address, as the host sees it",
			entry: tcpEntry("172.18.0.3:40000", "198.51.100.20:443", "192.168.1.53:40000"),
		},
		{
			name:  "container's connection the host NATs",
			entry: tcpEntry("172.18.0.4:40000", "198.51.100.30:443", "192.168.1.53:40000"),
			want:  &Connection{Namespace: appContainer.Namespace, Direction: Outgoing, DestinationClass: Public},
		},
		{
			name:  "proxy connection between two containers that the host picked up from the proxy's side",
			entry: tcpEntry("172.18.0.3:1050", "172.18.0.4:1051", "172.18.0.3:1050"),
		},
		{
			name:  "connection the host NATs for a container missing from the inventory",
			entry: tcpEntry("172.18.0.9:40000", "198.51.100.30:443", "192.168.1.53:40000"),
		},
		{
			name:  "container's connection on a network without NAT",
			entry: tcpEntry("172.18.0.4:40000", "198.51.100.30:443", "172.18.0.4:40000"),
			want:  &Connection{Namespace: appContainer.Namespace, Direction: Outgoing, DestinationClass: Public},
		},
		{
			name:  "host's connection to the LAN",
			entry: tcpEntry("192.168.1.53:40000", "192.168.1.20:445", "192.168.1.53:40000"),
		},
		{
			name:  "connection from the internet to a published port on a host with a public address",
			entry: withReplySource(tcpEntry("198.51.100.50:50000", "203.0.113.5:443", "198.51.100.50:50000"), "172.18.0.4:443"),
		},
		{
			name:  "connection from the internet to the host",
			entry: tcpEntry("198.51.100.50:50000", "192.168.1.53:443", "198.51.100.50:50000"),
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var connections []Connection
			if test.owner == nil {
				connections = hostTableConnections([]conntrack.Entry{test.entry}, testContainerAddresses, map[inventory.Namespace]bool{appContainer.Namespace: true})
			} else {
				connections = containerConnections(*test.owner, []conntrack.Entry{test.entry}, testContainerAddresses)
			}

			var want []Connection
			if test.want != nil {
				wantConnection := *test.want
				wantConnection.Protocol = test.entry.Protocol
				wantConnection.Original = test.entry.Original
				want = []Connection{wantConnection}
			}
			if !reflect.DeepEqual(connections, want) {
				t.Errorf("attributed\n%+v\nwant\n%+v", connections, want)
			}
		})
	}
}

func TestNothingInsideTheTunnelIsRecorded(t *testing.T) {
	tunnelAddress := netip.MustParseAddr("10.8.0.2")
	nothingFromTheTunnel := func(generated vpnNamespaceEntry) bool {
		entry := conntrack.Entry(generated)
		sentOverTunnel := entry.Original.Source.Addr() == tunnelAddress || entry.Reply.Destination.Addr() == tunnelAddress
		arrivedOverTunnel := entry.Original.Destination.Addr() == tunnelAddress && !slices.Contains(slices.Collect(maps.Values(vpnContainer.Addresses)), entry.Original.Source.Addr())
		return !sentOverTunnel && !arrivedOverTunnel || len(containerConnections(vpnContainer, []conntrack.Entry{entry}, testContainerAddresses)) == 0
	}
	if err := quick.Check(nothingFromTheTunnel, &quick.Config{MaxCount: 5000}); err != nil {
		t.Error(err)
	}
}

func TestReadTakesAContainersConnectionsFromTheHostOnlyWhenItsOwnTableIsEmpty(t *testing.T) {
	procRoot := t.TempDir()
	writeConntrack(t, procRoot, 1,
		"ipv4     2 tcp      6 299 ESTABLISHED src=172.18.0.3 dst=198.51.100.20 sport=40000 dport=443 src=198.51.100.20 dst=192.168.1.53 sport=443 dport=40000 [ASSURED] mark=0 zone=0 use=2\n"+
			"ipv4     2 tcp      6 299 ESTABLISHED src=172.18.0.4 dst=198.51.100.30 sport=40001 dport=443 src=198.51.100.30 dst=192.168.1.53 sport=443 dport=40001 [ASSURED] mark=0 zone=0 use=2\n")
	writeConntrack(t, procRoot, vpnContainer.PID, "ipv4     2 tcp      6 299 ESTABLISHED src=10.8.0.5 dst=198.51.100.20 sport=40000 dport=443 src=198.51.100.20 dst=172.18.0.3 sport=443 dport=40000 [ASSURED] mark=0 zone=0 use=2\n")
	writeConntrack(t, procRoot, appContainer.PID, "")

	connections, err := Read(procRoot, inventory.Inventory{Containers: []inventory.Container{vpnContainer, appContainer}}, discardLogger)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	want := []Connection{{
		Namespace:        appContainer.Namespace,
		Direction:        Outgoing,
		Protocol:         conntrack.ProtocolTCP,
		Original:         conntrack.Tuple{Source: netip.MustParseAddrPort("172.18.0.4:40001"), Destination: netip.MustParseAddrPort("198.51.100.30:443")},
		DestinationClass: Public,
	}}
	if !reflect.DeepEqual(connections, want) {
		t.Errorf("Read =\n%+v\nwant only app-1's connection from the host's table, and nothing from the tunnel client that vpn-1 forwards and NATs\n%+v", connections, want)
	}
}

func TestReadSkipsContainersThatStoppedBeforeTheirTableWasRead(t *testing.T) {
	procRoot := t.TempDir()
	writeConntrack(t, procRoot, 1, "ipv4     2 tcp      6 299 ESTABLISHED src=192.168.1.53 dst=198.51.100.40 sport=40000 dport=443 src=198.51.100.40 dst=192.168.1.53 sport=443 dport=40000 [ASSURED] mark=0 zone=0 use=2\n")

	connections, err := Read(procRoot, inventory.Inventory{Containers: []inventory.Container{appContainer}}, discardLogger)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if len(connections) != 1 || connections[0].Namespace.Kind != inventory.HostNamespace {
		t.Errorf("connections = %+v, want only the host's one", connections)
	}
}

func TestReadFailsWithoutTheHostTable(t *testing.T) {
	procRoot := t.TempDir()
	writeConntrack(t, procRoot, appContainer.PID, "")

	_, err := Read(procRoot, inventory.Inventory{Containers: []inventory.Container{appContainer}}, discardLogger)
	if !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("Read error = %v, want one matching fs.ErrNotExist, because PID 1 can't have exited", err)
	}
}

var (
	discardLogger = slog.New(slog.DiscardHandler)
	vpnContainer  = inventory.Container{
		Name:        "vpn-1",
		NetworkMode: "network-1",
		Addresses:   map[string]netip.Addr{"network-1": netip.MustParseAddr("172.18.0.3")},
		PID:         100,
		Namespace:   inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "vpn-1"},
		Interfaces:  []string{"lo", "tunl0", "tun0", "eth0"},
	}
	appContainer = inventory.Container{
		Name:        "app-1",
		NetworkMode: "network-1",
		Addresses:   map[string]netip.Addr{"network-1": netip.MustParseAddr("172.18.0.4")},
		PID:         200,
		Namespace:   inventory.Namespace{Kind: inventory.OwnNamespace, Owner: "app-1"},
		Interfaces:  []string{"lo", "tunl0", "eth0"},
	}
	testContainerAddresses = namespacesByAddress(inventory.Inventory{Containers: []inventory.Container{vpnContainer, appContainer}})
)

func tcpEntry(originalSource, originalDestination, replyDestination string) conntrack.Entry {
	return conntrack.Entry{
		Protocol: conntrack.ProtocolTCP,
		Original: conntrack.Tuple{Source: netip.MustParseAddrPort(originalSource), Destination: netip.MustParseAddrPort(originalDestination)},
		Reply:    conntrack.Tuple{Source: netip.MustParseAddrPort(originalDestination), Destination: netip.MustParseAddrPort(replyDestination)},
	}
}

func withReplySource(entry conntrack.Entry, replySource string) conntrack.Entry {
	entry.Reply.Source = netip.MustParseAddrPort(replySource)
	return entry
}

type vpnNamespaceEntry conntrack.Entry

var vpnNamespaceAddresses = []string{"172.18.0.3", "172.18.0.4", "172.18.0.1", "192.168.1.20", "10.8.0.2", "10.8.0.1", "127.0.0.1", "198.51.100.20", "203.0.113.9"}

func (vpnNamespaceEntry) Generate(random *rand.Rand, _ int) reflect.Value {
	randomAddressPort := func() netip.AddrPort {
		return netip.AddrPortFrom(netip.MustParseAddr(vpnNamespaceAddresses[random.Intn(len(vpnNamespaceAddresses))]), uint16(random.Intn(65536)))
	}
	original := conntrack.Tuple{Source: randomAddressPort(), Destination: randomAddressPort()}
	replyDestination := original.Source
	if random.Intn(2) == 0 {
		replyDestination = randomAddressPort()
	}
	protocols := []conntrack.Protocol{conntrack.ProtocolTCP, conntrack.ProtocolUDP}
	return reflect.ValueOf(vpnNamespaceEntry{
		Protocol: protocols[random.Intn(len(protocols))],
		Original: original,
		Reply:    conntrack.Tuple{Source: original.Destination, Destination: replyDestination},
	})
}

func fixtureInventory(t *testing.T) inventory.Inventory {
	t.Helper()
	routes := http.NewServeMux()
	routes.HandleFunc("GET /v1.44/containers/json", func(writer http.ResponseWriter, request *http.Request) {
		http.ServeFile(writer, request, filepath.Join(fixtureFolder, "docker", "containers.json"))
	})
	routes.HandleFunc("GET /v1.44/containers/{id}/json", func(writer http.ResponseWriter, request *http.Request) {
		http.ServeFile(writer, request, filepath.Join(fixtureFolder, "docker", "containers", filepath.Base(request.PathValue("id"))+".json"))
	})
	server := httptest.NewServer(routes)
	t.Cleanup(server.Close)

	dockerClient := docker.NewClient(config.DockerEndpoint{Network: "tcp", Address: server.Listener.Addr().String()})
	fixture, err := inventory.Read(context.Background(), dockerClient, filepath.Join(fixtureFolder, "proc"), discardLogger)
	if err != nil {
		t.Fatalf("inventory.Read: %v", err)
	}
	return fixture
}

func writeConntrack(t *testing.T, procRoot string, pid int, contents string) {
	t.Helper()
	conntrackPath := filepath.Join(procRoot, strconv.Itoa(pid), "net", "nf_conntrack")
	if err := os.MkdirAll(filepath.Dir(conntrackPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(conntrackPath, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}
