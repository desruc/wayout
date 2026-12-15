package snapshot

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/netdev"
	"github.com/desruc/wayout/internal/procfs"
)

type sanitisedContents struct {
	contents contents
}

func sanitise(raw contents) (sanitisedContents, error) {
	tunnelPIDs, err := findTunnelPIDs(raw.netFiles)
	if err != nil {
		return sanitisedContents{}, err
	}

	var snapshotSanitiser sanitiser
	containers := slices.SortedFunc(slices.Values(raw.containers), func(a, b docker.Container) int {
		return strings.Compare(a.ID, b.ID)
	})
	for _, container := range containers {
		containerNameFormat := appContainerNameFormat
		if tunnelPIDs[container.PID] && container.NetworkMode != "host" && !strings.HasPrefix(container.NetworkMode, containerNetworkModePrefix) {
			containerNameFormat = vpnContainerNameFormat
		}
		snapshotSanitiser.containerIDs.assign(container.ID, containerIDFormat)
		snapshotSanitiser.containerNames.assign(container.Name, containerNameFormat)
	}

	sanitised := contents{netFiles: map[int]map[procfs.NetFile][]byte{}}
	for _, network := range raw.networks {
		sanitisedNetwork, err := snapshotSanitiser.network(network)
		if err != nil {
			return sanitisedContents{}, err
		}
		sanitised.networks = append(sanitised.networks, sanitisedNetwork)
	}
	for _, container := range containers {
		sanitisedContainer, err := snapshotSanitiser.container(container)
		if err != nil {
			return sanitisedContents{}, fmt.Errorf("container %s: %w", container.Name, err)
		}
		sanitised.containers = append(sanitised.containers, sanitisedContainer)
	}
	for _, pid := range slices.Sorted(maps.Keys(raw.netFiles)) {
		sanitisedNetFiles, err := snapshotSanitiser.netFiles(raw.netFiles[pid])
		if err != nil {
			return sanitisedContents{}, fmt.Errorf("network files of PID %d: %w", pid, err)
		}
		sanitised.netFiles[pid] = sanitisedNetFiles
	}
	return sanitisedContents{contents: sanitised}, nil
}

const (
	containerIDFormat            = "%064x"
	appContainerNameFormat       = "app-%d"
	vpnContainerNameFormat       = "vpn-%d"
	networkNameFormat            = "network-%d"
	proxyHostNameFormat          = "host-%d"
	bridgeInterfaceNameFormat    = "br-%012x"
	vethInterfaceNameFormat      = "veth%07x"
	wireGuardInterfaceNameFormat = "wg-%d"
	tunnelInterfaceNameFormat    = "tun-%d"
	otherInterfaceNameFormat     = "if-%d"
	containerNetworkModePrefix   = "container:"
)

func findTunnelPIDs(netFiles map[int]map[procfs.NetFile][]byte) (map[int]bool, error) {
	tunnelPIDs := map[int]bool{}
	for pid, pidNetFiles := range netFiles {
		interfaces, err := netdev.Parse(bytes.NewReader(pidNetFiles[procfs.NetDevFile]))
		if err != nil {
			return nil, fmt.Errorf("net/dev of PID %d: %w", pid, err)
		}
		tunnelPIDs[pid] = slices.ContainsFunc(interfaces, netdev.Interface.IsTunnel)
	}
	return tunnelPIDs, nil
}

type sanitiser struct {
	addresses      addressMapper
	ports          portMapper
	containerIDs   nameMapper
	containerNames nameMapper
	networkNames   nameMapper
	interfaceNames nameMapper
	hostNames      nameMapper
}

func (snapshotSanitiser *sanitiser) network(network docker.Network) (docker.Network, error) {
	for _, subnet := range network.Subnets {
		if !slices.ContainsFunc(nonPublicPrefixes, func(nonPublicPrefix netip.Prefix) bool {
			return nonPublicPrefix.Bits() <= subnet.Bits() && nonPublicPrefix.Contains(subnet.Addr())
		}) {
			return docker.Network{}, fmt.Errorf("network %s uses the public subnet %s, which Wayout can't sanitise", network.Name, subnet)
		}
	}
	network.Name = snapshotSanitiser.networkName(network.Name)
	return network, nil
}

func (snapshotSanitiser *sanitiser) networkName(networkName string) string {
	if networkName == "bridge" || networkName == "host" || networkName == "none" {
		return networkName
	}
	return snapshotSanitiser.networkNames.assign(networkName, networkNameFormat)
}

func (snapshotSanitiser *sanitiser) container(container docker.Container) (docker.Container, error) {
	sanitised := container
	sanitised.ID = snapshotSanitiser.containerIDs.assign(container.ID, containerIDFormat)
	sanitised.Name = snapshotSanitiser.containerNames.mapped[container.Name]
	sanitised.NetworkMode = snapshotSanitiser.networkMode(container.NetworkMode)

	if container.Networks != nil {
		sanitised.Networks = map[string]docker.NetworkEndpoint{}
	}
	for _, networkName := range slices.Sorted(maps.Keys(container.Networks)) {
		address, err := snapshotSanitiser.addresses.mapAddress(container.Networks[networkName].IPv4Address)
		if err != nil {
			return docker.Container{}, err
		}
		sanitised.Networks[snapshotSanitiser.networkName(networkName)] = docker.NetworkEndpoint{IPv4Address: address}
	}

	var err error
	sanitised.ProxyEnvironment, err = container.ProxyEnvironment.MapValues(snapshotSanitiser.proxyURL)
	if err != nil {
		return docker.Container{}, err
	}
	return sanitised, nil
}

func (snapshotSanitiser *sanitiser) networkMode(networkMode string) string {
	switch {
	case networkMode == "" || networkMode == "default":
		return networkMode
	case strings.HasPrefix(networkMode, containerNetworkModePrefix):
		containerReference := strings.TrimPrefix(networkMode, containerNetworkModePrefix)
		if containerName, isName := snapshotSanitiser.containerNames.mapped[containerReference]; isName {
			return containerNetworkModePrefix + containerName
		}
		return containerNetworkModePrefix + snapshotSanitiser.containerIDs.assign(containerReference, containerIDFormat)
	default:
		return snapshotSanitiser.networkName(networkMode)
	}
}

func (snapshotSanitiser *sanitiser) proxyURL(proxyURL string) (string, error) {
	if proxyURL == "" {
		return "", nil
	}
	_, _, hasScheme := strings.Cut(proxyURL, "://")
	parseableURL := proxyURL
	if !hasScheme {
		parseableURL = "//" + proxyURL
	}
	parsedURL, err := url.Parse(parseableURL)
	if err != nil {
		return "", fmt.Errorf("proxy URL: %w", err)
	}

	host, err := snapshotSanitiser.proxyHost(parsedURL.Hostname())
	if err != nil {
		return "", err
	}
	switch portText := parsedURL.Port(); {
	case portText != "":
		port, err := strconv.ParseUint(portText, 10, 16)
		if err != nil {
			return "", fmt.Errorf("proxy URL port %q: %w", portText, err)
		}
		parsedURL.Host = net.JoinHostPort(host, strconv.Itoa(int(snapshotSanitiser.ports.mapPort(uint16(port)))))
	case strings.Contains(host, ":"):
		parsedURL.Host = "[" + host + "]"
	default:
		parsedURL.Host = host
	}

	if !hasScheme {
		return strings.TrimPrefix(parsedURL.String(), "//"), nil
	}
	return parsedURL.String(), nil
}

func (snapshotSanitiser *sanitiser) proxyHost(host string) (string, error) {
	if address, err := netip.ParseAddr(host); err == nil {
		mappedAddress, err := snapshotSanitiser.addresses.mapAddress(address)
		return mappedAddress.String(), err
	}
	if containerName, isContainer := snapshotSanitiser.containerNames.mapped[host]; isContainer {
		return containerName, nil
	}
	if host == "" || host == "localhost" {
		return host, nil
	}
	return snapshotSanitiser.hostNames.assign(host, proxyHostNameFormat), nil
}

func (snapshotSanitiser *sanitiser) netFiles(netFiles map[procfs.NetFile][]byte) (map[procfs.NetFile][]byte, error) {
	sanitisedNetFiles := map[procfs.NetFile][]byte{}
	for _, netFile := range slices.Sorted(maps.Keys(netFiles)) {
		var sanitisedFile []byte
		var err error
		switch netFile {
		case procfs.ConntrackFile:
			sanitisedFile, err = snapshotSanitiser.conntrack(netFiles[netFile])
		case procfs.NetDevFile:
			sanitisedFile, err = snapshotSanitiser.netDev(netFiles[netFile])
		default:
			err = fmt.Errorf("no sanitiser for net/%s", netFile)
		}
		if err != nil {
			return nil, err
		}
		sanitisedNetFiles[netFile] = sanitisedFile
	}
	return sanitisedNetFiles, nil
}

var conntrackFieldPattern = regexp.MustCompile(`\S+`)

func (snapshotSanitiser *sanitiser) conntrack(table []byte) ([]byte, error) {
	var fieldErrors []error
	sanitisedTable := conntrackFieldPattern.ReplaceAllFunc(table, func(field []byte) []byte {
		sanitisedField, err := snapshotSanitiser.conntrackField(string(field))
		fieldErrors = append(fieldErrors, err)
		return []byte(sanitisedField)
	})
	if err := errors.Join(fieldErrors...); err != nil {
		return nil, fmt.Errorf("nf_conntrack: %w", err)
	}
	return sanitisedTable, nil
}

func (snapshotSanitiser *sanitiser) conntrackField(field string) (string, error) {
	key, value, isKeyValue := strings.Cut(field, "=")
	if !isKeyValue {
		return field, nil
	}
	if key == "sport" || key == "dport" {
		port, err := strconv.ParseUint(value, 10, 16)
		if err != nil {
			return "", fmt.Errorf("%s=%s isn't a port", key, value)
		}
		return key + "=" + strconv.Itoa(int(snapshotSanitiser.ports.mapPort(uint16(port)))), nil
	}
	address, err := netip.ParseAddr(value)
	if err != nil {
		return field, nil
	}
	mappedAddress, err := snapshotSanitiser.addresses.mapAddress(address)
	if err != nil {
		return "", err
	}
	return key + "=" + mappedAddress.String(), nil
}

func (snapshotSanitiser *sanitiser) netDev(netDev []byte) ([]byte, error) {
	if _, err := netdev.Parse(bytes.NewReader(netDev)); err != nil {
		return nil, fmt.Errorf("dev: %w", err)
	}
	var sanitisedNetDev bytes.Buffer
	for line := range strings.Lines(string(netDev)) {
		interfaceName, counters, isInterfaceLine := strings.Cut(line, ":")
		if !isInterfaceLine {
			sanitisedNetDev.WriteString(line)
			continue
		}
		fmt.Fprintf(&sanitisedNetDev, "%6s:%s", snapshotSanitiser.interfaceName(strings.TrimSpace(interfaceName)), counters)
	}
	return sanitisedNetDev.Bytes(), nil
}

var (
	genericInterfacePattern = regexp.MustCompile(`^(lo|eth\d+|en(o|s|p\d+s)\d+(f\d+)?|wlan\d+|wl(o|s|p\d+s)\d+|bond\d+|br\d+|docker\d+|virbr\d+|dummy\d+|tun\d+|tap\d+|wg\d+|tunl0|sit0|gre0|gretap0|erspan0|ip_vti0|ip6_vti0|ip6tnl0|ip6gre0)$`)
	bridgeInterfacePattern  = regexp.MustCompile(`^br-[0-9a-f]+$`)
	vethInterfacePattern    = regexp.MustCompile(`^veth[0-9a-f]+$`)
)

func (snapshotSanitiser *sanitiser) interfaceName(interfaceName string) string {
	switch {
	case genericInterfacePattern.MatchString(interfaceName):
		return interfaceName
	case bridgeInterfacePattern.MatchString(interfaceName):
		return snapshotSanitiser.interfaceNames.assign(interfaceName, bridgeInterfaceNameFormat)
	case vethInterfacePattern.MatchString(interfaceName):
		return snapshotSanitiser.interfaceNames.assign(interfaceName, vethInterfaceNameFormat)
	case strings.HasPrefix(interfaceName, "wg"):
		return snapshotSanitiser.interfaceNames.assign(interfaceName, wireGuardInterfaceNameFormat)
	case netdev.Interface{Name: interfaceName}.IsTunnel():
		return snapshotSanitiser.interfaceNames.assign(interfaceName, tunnelInterfaceNameFormat)
	default:
		return snapshotSanitiser.interfaceNames.assign(interfaceName, otherInterfaceNameFormat)
	}
}

type nameMapper struct {
	mapped      map[string]string
	formatCount map[string]int
}

func (mapper *nameMapper) assign(original, format string) string {
	if mappedName, isMapped := mapper.mapped[original]; isMapped {
		return mappedName
	}
	if mapper.mapped == nil {
		mapper.mapped = map[string]string{}
		mapper.formatCount = map[string]int{}
	}
	mapper.formatCount[format]++
	mappedName := fmt.Sprintf(format, mapper.formatCount[format])
	mapper.mapped[original] = mappedName
	return mappedName
}

const firstMappedPort = 1024

type portMapper struct {
	mapped map[uint16]uint16
}

func (mapper *portMapper) mapPort(port uint16) uint16 {
	if port < firstMappedPort {
		return port
	}
	if mappedPort, isMapped := mapper.mapped[port]; isMapped {
		return mappedPort
	}
	if mapper.mapped == nil {
		mapper.mapped = map[uint16]uint16{}
	}
	mappedPort := firstMappedPort + uint16(len(mapper.mapped))
	mapper.mapped[port] = mappedPort
	return mappedPort
}

var nonPublicPrefixes = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("10.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"),
	netip.MustParsePrefix("169.254.0.0/16"),
	netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("224.0.0.0/4"),
	netip.MustParsePrefix("240.0.0.0/4"),
	netip.MustParsePrefix("::/128"),
	netip.MustParsePrefix("::1/128"),
	netip.MustParsePrefix("fc00::/7"),
	netip.MustParsePrefix("fe80::/10"),
	netip.MustParsePrefix("ff00::/8"),
}

var (
	standInIPv4Prefixes = []netip.Prefix{
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("198.18.0.0/15"),
	}
	standInIPv6Prefix = netip.MustParsePrefix("2001:db8::/32")
)

func isPublic(address netip.Addr) bool {
	return address.IsValid() && !slices.ContainsFunc(nonPublicPrefixes, func(nonPublicPrefix netip.Prefix) bool {
		return nonPublicPrefix.Contains(address.Unmap())
	})
}

type addressMapper struct {
	mapped          map[netip.Addr]netip.Addr
	mappedIPv4Count int
	mappedIPv6Count int
}

func (mapper *addressMapper) mapAddress(address netip.Addr) (netip.Addr, error) {
	if !isPublic(address) {
		return address, nil
	}
	if address.Is4In6() {
		mappedAddress, err := mapper.mapAddress(address.Unmap())
		return netip.AddrFrom16(mappedAddress.As16()), err
	}
	if mappedAddress, isMapped := mapper.mapped[address]; isMapped {
		return mappedAddress, nil
	}
	if mapper.mapped == nil {
		mapper.mapped = map[netip.Addr]netip.Addr{}
	}

	if address.Is6() {
		mapper.mappedIPv6Count++
		mapper.mapped[address] = standInIPv6(mapper.mappedIPv6Count)
		return mapper.mapped[address], nil
	}
	mappedAddress, err := standInIPv4(mapper.mappedIPv4Count)
	if err != nil {
		return netip.Addr{}, err
	}
	mapper.mappedIPv4Count++
	mapper.mapped[address] = mappedAddress
	return mappedAddress, nil
}

func standInIPv6(index int) netip.Addr {
	standIn := standInIPv6Prefix.Addr().As16()
	binary.BigEndian.PutUint64(standIn[8:], uint64(index))
	return netip.AddrFrom16(standIn)
}

func standInIPv4(index int) (netip.Addr, error) {
	remaining := uint32(index)
	for _, standInPrefix := range standInIPv4Prefixes {
		prefixSize := uint32(1) << (32 - standInPrefix.Bits())
		if remaining < prefixSize {
			standIn := standInPrefix.Addr().As4()
			binary.BigEndian.PutUint32(standIn[:], binary.BigEndian.Uint32(standIn[:])+remaining)
			return netip.AddrFrom4(standIn), nil
		}
		remaining -= prefixSize
	}
	return netip.Addr{}, fmt.Errorf("the snapshot has more than %d distinct public IPv4 addresses, more than Wayout can sanitise", index)
}
