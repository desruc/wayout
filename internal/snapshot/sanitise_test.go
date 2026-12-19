package snapshot

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"net"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/ipclass"
	"github.com/desruc/wayout/internal/netdev"
	"github.com/desruc/wayout/internal/procfs"
)

const propertySeeds = 200

func TestSanitiseLeavesNoPublicAddressOutsideTheStandInRanges(t *testing.T) {
	for seed := range uint64(propertySeeds) {
		files := sanitisedFiles(t, randomContents(seed))

		for path, fileContents := range files {
			for _, address := range addressesIn(fileContents) {
				if ipclass.IsPublic(address) && !isStandIn(address) {
					t.Fatalf("seed %d: %s holds the public address %s, want only stand-ins", seed, path, address)
				}
			}
		}
	}
}

func TestSanitiseMapsEachValueTheSameWayEverywhere(t *testing.T) {
	for seed := range uint64(propertySeeds) {
		raw := randomContents(seed)
		sanitised, err := sanitise(raw)
		if err != nil {
			t.Fatalf("seed %d: sanitise: %v", seed, err)
		}
		if !reflect.DeepEqual(sanitisedFiles(t, raw), sanitisedFiles(t, raw)) {
			t.Fatalf("seed %d: sanitising the same snapshot twice gave different files", seed)
		}

		addresses := bijection[netip.Addr]{}
		ports := bijection[uint16]{}
		interfaceNames := bijection[string]{}
		for pid, netFiles := range raw.netFiles {
			rawInterfaces, rawErr := netdev.Parse(bytes.NewReader(netFiles[procfs.NetDevFile]))
			sanitisedInterfaces, sanitisedErr := netdev.Parse(bytes.NewReader(sanitised.contents.netFiles[pid][procfs.NetDevFile]))
			if err := errors.Join(rawErr, sanitisedErr); err != nil || len(sanitisedInterfaces) != len(rawInterfaces) {
				t.Fatalf("seed %d: PID %d has %d interfaces (error %v), want %d", seed, pid, len(sanitisedInterfaces), err, len(rawInterfaces))
			}
			for index, rawInterface := range rawInterfaces {
				interfaceNames.add(t, seed, rawInterface.Name, sanitisedInterfaces[index].Name)
			}

			rawTable := conntrack.Parse(netFiles[procfs.ConntrackFile])
			sanitisedTable := conntrack.Parse(sanitised.contents.netFiles[pid][procfs.ConntrackFile])
			if len(sanitisedTable.Entries) != len(rawTable.Entries) || sanitisedTable.Skipped != rawTable.Skipped {
				t.Fatalf("seed %d: PID %d has %d entries and %d skipped, want %d and %d", seed, pid, len(sanitisedTable.Entries), sanitisedTable.Skipped, len(rawTable.Entries), rawTable.Skipped)
			}
			for index, rawEntry := range rawTable.Entries {
				sanitisedEntry := sanitisedTable.Entries[index]
				for _, tuples := range [][2]conntrack.Tuple{{rawEntry.Original, sanitisedEntry.Original}, {rawEntry.Reply, sanitisedEntry.Reply}} {
					addresses.add(t, seed, tuples[0].Source.Addr(), tuples[1].Source.Addr())
					addresses.add(t, seed, tuples[0].Destination.Addr(), tuples[1].Destination.Addr())
					ports.add(t, seed, tuples[0].Source.Port(), tuples[1].Source.Port())
					ports.add(t, seed, tuples[0].Destination.Port(), tuples[1].Destination.Port())
				}
			}
		}
		sanitisedNetworkNames := map[string]string{}
		for index, network := range raw.networks {
			sanitisedNetworkNames[network.Name] = sanitised.contents.networks[index].Name
		}
		rawContainers := slices.SortedFunc(slices.Values(raw.containers), func(a, b docker.Container) int { return strings.Compare(a.ID, b.ID) })
		sanitisedContainerReferences := map[string]string{}
		for index, container := range rawContainers {
			sanitisedContainerReferences[container.ID] = sanitised.contents.containers[index].ID
			sanitisedContainerReferences[container.Name] = sanitised.contents.containers[index].Name
		}
		for index, container := range rawContainers {
			for networkName, endpoint := range container.Networks {
				addresses.add(t, seed, endpoint.IPv4Address, sanitised.contents.containers[index].Networks[sanitisedNetworkNames[networkName]].IPv4Address)
			}
			if containerReference, isContainerMode := strings.CutPrefix(container.NetworkMode, containerNetworkModePrefix); isContainerMode {
				if wantNetworkMode := containerNetworkModePrefix + sanitisedContainerReferences[containerReference]; sanitised.contents.containers[index].NetworkMode != wantNetworkMode {
					t.Fatalf("seed %d: network mode %s became %s, want %s", seed, container.NetworkMode, sanitised.contents.containers[index].NetworkMode, wantNetworkMode)
				}
			}
		}

		for rawAddress, sanitisedAddress := range addresses.forward {
			if ipclass.IsPublic(rawAddress) && !isStandIn(sanitisedAddress) || !ipclass.IsPublic(rawAddress) && sanitisedAddress != rawAddress {
				t.Fatalf("seed %d: %s mapped to %s, want public addresses mapped to stand-ins and others kept", seed, rawAddress, sanitisedAddress)
			}
		}
		for rawPort, sanitisedPort := range ports.forward {
			if rawPort < firstMappedPort && sanitisedPort != rawPort || rawPort >= firstMappedPort && sanitisedPort < firstMappedPort {
				t.Fatalf("seed %d: port %d mapped to %d, want ports below %d kept and the rest mapped above it", seed, rawPort, sanitisedPort, firstMappedPort)
			}
		}
	}
}

func TestSanitiseReplacesEveryName(t *testing.T) {
	for seed := range uint64(propertySeeds) {
		raw := randomContents(seed)
		files := sanitisedFiles(t, raw)

		var originals []string
		for _, container := range raw.containers {
			originals = append(originals, container.ID, container.Name)
			proxyURL, err := url.Parse(container.ProxyEnvironment.HTTPProxy)
			if err != nil {
				t.Fatalf("seed %d: proxy URL: %v", seed, err)
			}
			if _, err := netip.ParseAddr(proxyURL.Hostname()); err != nil && proxyURL.Hostname() != "" && proxyURL.Hostname() != "localhost" {
				originals = append(originals, proxyURL.Hostname())
			}
		}
		for _, network := range raw.networks {
			if network.Name != "bridge" && network.Name != "host" && network.Name != "none" {
				originals = append(originals, network.Name)
			}
		}
		for _, netFiles := range raw.netFiles {
			for _, match := range regexp.MustCompile(`(?m)^ *([^ :]+):`).FindAllSubmatch(netFiles[procfs.NetDevFile], -1) {
				if !genericInterfacePattern.Match(match[1]) {
					originals = append(originals, string(match[1]))
				}
			}
		}

		for path, fileContents := range files {
			for _, original := range originals {
				if strings.Contains(path, original) || bytes.Contains(fileContents, []byte(original)) {
					t.Fatalf("seed %d: %s holds the original name %q:\n%s", seed, path, original, fileContents)
				}
			}
		}
	}
}

func TestSanitiseNamesOnlyContainersWithTheirOwnTunnelVPNs(t *testing.T) {
	const (
		vpnContainerID    = "1000000000000000000000000000000000000000000000000000000000000000"
		routedContainerID = "2000000000000000000000000000000000000000000000000000000000000000"
		hostContainerID   = "3000000000000000000000000000000000000000000000000000000000000000"
		plainContainerID  = "4000000000000000000000000000000000000000000000000000000000000000"
	)
	tunnelNetDev := netDev("lo", "eth0", "tun0")
	raw := contents{
		containers: []docker.Container{
			{ID: plainContainerID, Name: "plain", PID: 40, NetworkMode: "bridge"},
			{ID: routedContainerID, Name: "routed", PID: 20, NetworkMode: "container:" + vpnContainerID},
			{ID: vpnContainerID, Name: "tunnelled", PID: 10, NetworkMode: "bridge"},
			{ID: hostContainerID, Name: "hosted", PID: 30, NetworkMode: "host"},
		},
		netFiles: map[int]map[procfs.NetFile][]byte{
			1:  {procfs.NetDevFile: netDev("lo", "eth0", "wg0")},
			10: {procfs.NetDevFile: tunnelNetDev},
			20: {procfs.NetDevFile: tunnelNetDev},
			30: {procfs.NetDevFile: netDev("lo", "eth0", "wg0")},
			40: {procfs.NetDevFile: netDev("lo", "eth0")},
		},
	}

	sanitised, err := sanitise(raw)
	if err != nil {
		t.Fatalf("sanitise: %v", err)
	}

	var names, networkModes []string
	for _, container := range sanitised.contents.containers {
		names = append(names, container.Name)
		networkModes = append(networkModes, container.NetworkMode)
	}
	if wantNames := []string{"vpn-1", "app-1", "app-2", "app-3"}; !reflect.DeepEqual(names, wantNames) {
		t.Errorf("names = %v, want %v", names, wantNames)
	}
	if wantNetworkModes := []string{"bridge", "container:" + fmt.Sprintf(containerIDFormat, 1), "host", "bridge"}; !reflect.DeepEqual(networkModes, wantNetworkModes) {
		t.Errorf("network modes = %v, want %v", networkModes, wantNetworkModes)
	}
}

func TestSanitiseMapsProxyHostsAndPorts(t *testing.T) {
	raw := contents{
		containers: []docker.Container{
			{ID: "a", Name: "forwarder"},
			{ID: "b", Name: "client", ProxyEnvironment: docker.ProxyEnvironment{
				HTTPProxy:          "http://forwarder:8888",
				HTTPSProxy:         "forwarder:8888",
				AllProxy:           "socks5h://198.51.100.7:1080",
				HTTPProxyLowercase: "http://proxy.home.internal:3128/",
			}},
		},
		netFiles: map[int]map[procfs.NetFile][]byte{},
	}

	sanitised, err := sanitise(raw)
	if err != nil {
		t.Fatalf("sanitise: %v", err)
	}

	want := docker.ProxyEnvironment{
		HTTPProxy:          "http://app-1:1024",
		HTTPSProxy:         "app-1:1024",
		AllProxy:           "socks5h://192.0.2.0:1025",
		HTTPProxyLowercase: "http://host-1:1026/",
	}
	if got := sanitised.contents.containers[1].ProxyEnvironment; got != want {
		t.Errorf("proxy environment =\n%+v\nwant\n%+v", got, want)
	}
}

func TestAddressMapperOverflowsFromTheDocumentationRangesToTheBenchmarkingRange(t *testing.T) {
	var mapper addressMapper
	mappedAddresses := map[netip.Addr]bool{}
	var lastDocumentationAddress, firstBenchmarkingAddress netip.Addr

	for index := range 770 {
		mappedAddress, err := mapper.mapAddress(netip.AddrFrom4([4]byte{1, 0, byte(index >> 8), byte(index)}))
		if err != nil {
			t.Fatalf("mapAddress: %v", err)
		}
		mappedAddresses[mappedAddress] = true
		switch index {
		case 767:
			lastDocumentationAddress = mappedAddress
		case 768:
			firstBenchmarkingAddress = mappedAddress
		}
	}

	if len(mappedAddresses) != 770 {
		t.Errorf("mapped 770 addresses to %d distinct ones, want 770", len(mappedAddresses))
	}
	if lastDocumentationAddress != netip.MustParseAddr("203.0.113.255") || firstBenchmarkingAddress != netip.MustParseAddr("198.18.0.0") {
		t.Errorf("addresses 768 and 769 = %s and %s, want 203.0.113.255 and 198.18.0.0", lastDocumentationAddress, firstBenchmarkingAddress)
	}
}

func TestSanitiseRefusesADockerNetworkWithAPublicSubnet(t *testing.T) {
	raw := contents{
		networks: []docker.Network{{Name: "outside", Driver: "bridge", Subnets: []netip.Prefix{netip.MustParsePrefix("198.51.100.0/24")}}},
		netFiles: map[int]map[procfs.NetFile][]byte{},
	}

	_, err := sanitise(raw)

	if err == nil || !strings.Contains(err.Error(), "public subnet") {
		t.Errorf("sanitise error = %v, want the public subnet refused", err)
	}
}

func sanitisedFiles(t *testing.T, raw contents) map[string][]byte {
	sanitised, err := sanitise(raw)
	if err != nil {
		t.Fatalf("sanitise: %v", err)
	}
	files, err := sanitised.contents.files()
	if err != nil {
		t.Fatalf("files: %v", err)
	}
	return files
}

type bijection[Value comparable] struct {
	forward  map[Value]Value
	backward map[Value]Value
}

func (pairs *bijection[Value]) add(t *testing.T, seed uint64, raw, sanitised Value) {
	if pairs.forward == nil {
		pairs.forward, pairs.backward = map[Value]Value{}, map[Value]Value{}
	}
	if earlier, seen := pairs.forward[raw]; seen && earlier != sanitised {
		t.Fatalf("seed %d: %v mapped to both %v and %v", seed, raw, earlier, sanitised)
	}
	if earlier, seen := pairs.backward[sanitised]; seen && earlier != raw {
		t.Fatalf("seed %d: %v and %v both mapped to %v", seed, earlier, raw, sanitised)
	}
	pairs.forward[raw], pairs.backward[sanitised] = sanitised, raw
}

func isStandIn(address netip.Addr) bool {
	for _, standInPrefix := range append([]netip.Prefix{standInIPv6Prefix}, standInIPv4Prefixes...) {
		if standInPrefix.Contains(address.Unmap()) {
			return true
		}
	}
	return false
}

var addressCandidatePattern = regexp.MustCompile(`\d{1,3}(\.\d{1,3}){3}|[0-9A-Fa-f.:]+`)

func addressesIn(fileContents []byte) []netip.Addr {
	var addresses []netip.Addr
	for _, candidate := range addressCandidatePattern.FindAll(fileContents, -1) {
		if address, err := netip.ParseAddr(strings.Trim(string(candidate), ".:")); err == nil {
			addresses = append(addresses, address)
		}
	}
	return addresses
}

func randomContents(seed uint64) contents {
	random := rand.New(rand.NewPCG(seed, 0))
	addresses := make([]netip.Addr, 1+random.IntN(30))
	for index := range addresses {
		addresses[index] = randomAddress(random)
	}
	pickAddress := func() netip.Addr { return addresses[random.IntN(len(addresses))] }
	pickPort := func() uint16 {
		if random.IntN(4) == 0 {
			return uint16(random.IntN(firstMappedPort))
		}
		return uint16(random.IntN(1 << 16))
	}

	generated := contents{
		networks: []docker.Network{{Name: "bridge", Driver: "bridge", Subnets: []netip.Prefix{netip.MustParsePrefix("172.17.0.0/16")}}, {Name: "host", Driver: "host"}},
		netFiles: map[int]map[procfs.NetFile][]byte{},
	}
	networkNames := []string{"bridge", "host"}
	for index := range random.IntN(4) {
		networkName := randomName(random)
		networkNames = append(networkNames, networkName)
		generated.networks = append(generated.networks, docker.Network{Name: networkName, Driver: "bridge", Subnets: []netip.Prefix{netip.PrefixFrom(netip.AddrFrom4([4]byte{172, byte(18 + index), 0, 0}), 16)}})
	}

	pids := []int{hostPID}
	for index := range 1 + random.IntN(6) {
		container := docker.Container{ID: randomHex(random, 64), Name: randomName(random), Status: "running", PID: 100 + index}
		if random.IntN(5) == 0 {
			container.Status, container.PID = "exited", 0
		} else {
			pids = append(pids, container.PID)
		}
		switch choice := random.IntN(4); {
		case choice == 0 && len(generated.containers) > 0:
			networkContainer := generated.containers[random.IntN(len(generated.containers))]
			container.NetworkMode = containerNetworkModePrefix + []string{networkContainer.ID, networkContainer.Name}[random.IntN(2)]
		default:
			container.NetworkMode = networkNames[random.IntN(len(networkNames))]
			container.Networks = map[string]docker.NetworkEndpoint{container.NetworkMode: {}}
			if address := pickAddress(); address.Is4() {
				container.Networks[container.NetworkMode] = docker.NetworkEndpoint{IPv4Address: address}
			}
		}
		if random.IntN(3) == 0 {
			proxyHosts := []string{randomName(random), pickAddress().String(), "localhost"}
			if len(generated.containers) > 0 {
				proxyHosts = append(proxyHosts, generated.containers[0].Name)
			}
			container.ProxyEnvironment.HTTPProxy = "http://" + net.JoinHostPort(proxyHosts[random.IntN(len(proxyHosts))], strconv.Itoa(int(pickPort())))
		}
		generated.containers = append(generated.containers, container)
	}

	sharedInterfaceNames := []string{"tun0", "wg0", "tunl0", "docker0", "br-" + randomHex(random, 12), "veth" + randomHex(random, 7), "wg" + randomName(random), randomName(random), randomName(random)}
	for _, pid := range pids {
		interfaceNames := []string{"lo", "eth0"}
		for range random.IntN(4) {
			interfaceNames = append(interfaceNames, sharedInterfaceNames[random.IntN(len(sharedInterfaceNames))])
		}
		var table strings.Builder
		for range random.IntN(20) {
			source, destination, sourcePort, destinationPort := pickAddress(), pickAddress(), pickPort(), pickPort()
			family, familyNumber := "ipv4", 2
			if source.Is6() || destination.Is6() {
				family, familyNumber = "ipv6", 10
			}
			fmt.Fprintf(&table, "%-8s %d tcp      6 100 ESTABLISHED src=%s dst=%s sport=%d dport=%d src=%s dst=%s sport=%d dport=%d [ASSURED] mark=0 zone=0 use=2\n",
				family, familyNumber, source, destination, sourcePort, destinationPort, destination, pickAddress(), destinationPort, pickPort())
		}
		generated.netFiles[pid] = map[procfs.NetFile][]byte{
			procfs.NetDevFile:    netDev(interfaceNames...),
			procfs.ConntrackFile: []byte(table.String()),
		}
	}
	return generated
}

func randomAddress(random *rand.Rand) netip.Addr {
	switch random.IntN(6) {
	case 0:
		return netip.AddrFrom4([4]byte{10, byte(random.IntN(256)), byte(random.IntN(256)), byte(random.IntN(256))})
	case 1:
		return netip.AddrFrom4([4]byte{192, 0, 2, byte(random.IntN(256))})
	case 2:
		var address [16]byte
		for index := range address {
			address[index] = byte(random.IntN(256))
		}
		address[0] = 0x2a
		return netip.AddrFrom16(address)
	default:
		return netip.AddrFrom4([4]byte{byte(random.IntN(256)), byte(random.IntN(256)), byte(random.IntN(256)), byte(random.IntN(256))})
	}
}

func randomName(random *rand.Rand) string {
	name := make([]byte, 10)
	for index := range name {
		name[index] = byte('g' + random.IntN(20))
	}
	return string(name)
}

func randomHex(random *rand.Rand, length int) string {
	hex := make([]byte, length)
	for index := range hex {
		hex[index] = "0123456789abcdef"[random.IntN(16)]
	}
	return string(hex)
}

func netDev(interfaceNames ...string) []byte {
	var netDevContents strings.Builder
	netDevContents.WriteString("Inter-|   Receive                                                |  Transmit\n")
	netDevContents.WriteString(" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n")
	for _, interfaceName := range interfaceNames {
		fmt.Fprintf(&netDevContents, "%6s:    1200      15    0    0    0     0          0         0     1200      15    0    0    0     0       0          0\n", interfaceName)
	}
	return []byte(netDevContents.String())
}
