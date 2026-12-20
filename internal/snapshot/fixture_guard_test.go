package snapshot

import (
	"bytes"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io/fs"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/ipclass"
	"github.com/desruc/wayout/internal/procfs"
)

const (
	moduleRoot             = "../.."
	networkOwnerNameFormat = "owner-%d"
)

func TestFixturesHoldOnlyStandInAddressesAndGenericNames(t *testing.T) {
	if _, err := os.Stat(filepath.Join(moduleRoot, "go.mod")); err != nil {
		t.Fatalf("want the module root at %s: %v", moduleRoot, err)
	}

	var fixturePaths []string
	err := filepath.WalkDir(moduleRoot, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if entry.IsDir() && path != moduleRoot && strings.HasPrefix(entry.Name(), ".") {
			return filepath.SkipDir
		}
		if !entry.IsDir() && slices.Contains(strings.Split(filepath.ToSlash(path), "/"), "testdata") {
			fixturePaths = append(fixturePaths, path)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("walk %s: %v", moduleRoot, err)
	}
	if len(fixturePaths) == 0 {
		t.Fatalf("found no files in testdata folders under %s", moduleRoot)
	}

	for _, fixturePath := range fixturePaths {
		contents, err := os.ReadFile(fixturePath)
		if err != nil {
			t.Fatalf("read %s: %v", fixturePath, err)
		}
		relativePath, err := filepath.Rel(moduleRoot, fixturePath)
		if err != nil {
			t.Fatalf("%s: %v", fixturePath, err)
		}
		for _, problem := range fixtureProblems(relativePath, contents) {
			t.Errorf("%s %s", relativePath, problem)
		}
	}
}

func TestFixtureGuardCatchesPublicAddressesAndOriginalNames(t *testing.T) {
	plantedFixtures := []struct {
		path     string
		contents string
	}{
		{"proc/1/net/nf_conntrack", "ipv4     2 udp      17 29 src=10.8.0.2 dst=1.0.0.1 sport=1024 dport=53 src=1.0.0.1 dst=10.8.0.2 sport=53 dport=1024 mark=0 zone=0 use=2\n"},
		{"proc/1/net/dev", string(netDev("lo", "eth0", "uplink"))},
		{"docker/networks.json", `[{"Name": "media", "Driver": "bridge", "IPAM": {"Config": [{"Subnet": "172.18.0.0/16"}]}}]`},
		{"docker/containers/1.json", `{"Name": "/media-server", "HostConfig": {"NetworkMode": "bridge"}, "NetworkSettings": {"Networks": {"bridge": {"IPAddress": "172.17.0.2"}}}}`},
		{"docker/containers/2.json", `{"Name": "/app-1", "HostConfig": {"NetworkMode": "bridge"}, "Config": {"Env": ["HTTP_PROXY=http://proxy.example.com:3128"]}}`},
		{"dbip-asn-lite.csv", `192.0.2.0,192.0.2.255,64496,"Example Networks, Inc."` + "\n"},
		{"dbip-asn-lite.csv", "1.0.0.0,1.0.0.255,64496,owner-1\n"},
	}
	for _, planted := range plantedFixtures {
		if problems := fixtureProblems(planted.path, []byte(planted.contents)); len(problems) == 0 {
			t.Errorf("%s: found no problem in a fixture with a public address or original name:\n%s", planted.path, planted.contents)
		}
	}

	keptConntrack := "ipv4     2 udp      17 29 src=192.168.1.20 dst=224.0.0.251 sport=5353 dport=5353 src=239.255.255.250 dst=192.168.1.20 sport=1900 dport=1900 mark=0 zone=0 use=2\n" +
		"ipv4     2 tcp      6 300 ESTABLISHED src=172.17.0.2 dst=198.18.0.1 sport=1024 dport=443 src=198.18.0.1 dst=192.0.2.1 sport=443 dport=1024 [ASSURED] mark=0 zone=0 use=2\n"
	if problems := fixtureProblems("proc/1/net/nf_conntrack", []byte(keptConntrack)); len(problems) > 0 {
		t.Errorf("found problems in a fixture with only multicast, private and stand-in addresses: %v", problems)
	}
}

func fixtureProblems(fixturePath string, contents []byte) []string {
	var problems []string
	for _, address := range addressesIn(contents) {
		if ipclass.IsPublic(address) && !isStandIn(address) {
			problems = append(problems, fmt.Sprintf("holds the public address %s: fixtures may hold only non-public and stand-in addresses, so write the data with `wayout snapshot` or `wayout sanitise`", address))
		}
	}

	originalNames, err := originalNamesIn(fixturePath, contents)
	if err != nil {
		return append(problems, err.Error())
	}
	for _, originalName := range originalNames {
		problems = append(problems, fmt.Sprintf("holds the name %q: fixtures may hold only the names the sanitiser writes, so write the data with `wayout snapshot` or `wayout sanitise`, or rename it by hand to a name the sanitiser keeps, one of the name formats in sanitise.go, or owner-<n> for a network owner", originalName))
	}
	return problems
}

var containerIDPattern = regexp.MustCompile(`^[0-9a-f]{64}$`)

func originalNamesIn(fixturePath string, contents []byte) ([]string, error) {
	var originalNames []string
	switch fileName := filepath.Base(fixturePath); {
	case fileName == string(procfs.ConntrackFile):
		return nil, nil

	case fileName == string(procfs.NetDevFile):
		for line := range strings.Lines(string(contents)) {
			interfaceName, _, isInterfaceLine := strings.Cut(line, ":")
			interfaceName = strings.TrimSpace(interfaceName)
			if isInterfaceLine && !genericInterfacePattern.MatchString(interfaceName) &&
				!slices.ContainsFunc([]string{bridgeInterfaceNameFormat, vethInterfaceNameFormat, wireGuardInterfaceNameFormat, tunnelInterfaceNameFormat, otherInterfaceNameFormat}, func(format string) bool {
					return matchesFormat(interfaceName, format)
				}) {
				originalNames = append(originalNames, interfaceName)
			}
		}

	case fileName == networksFile:
		networks, err := docker.UnmarshalNetworks(contents)
		if err != nil {
			return nil, fmt.Errorf("can't be read as a Docker network list to check its names: %w", err)
		}
		for _, network := range networks {
			if !isGenericNetworkName(network.Name) {
				originalNames = append(originalNames, network.Name)
			}
		}

	case fileName == containerListFile:
		var containerList []struct{ Names []string }
		if err := json.Unmarshal(contents, &containerList); err != nil {
			return nil, fmt.Errorf("can't be read as a Docker container list to check its names: %w", err)
		}
		for _, containerSummary := range containerList {
			for _, containerName := range containerSummary.Names {
				if !isGenericContainerName(strings.TrimPrefix(containerName, "/")) {
					originalNames = append(originalNames, containerName)
				}
			}
		}

	case filepath.Ext(fileName) == ".json":
		container, err := docker.UnmarshalContainer(contents)
		if err != nil {
			return nil, fmt.Errorf("can't be read as a Docker container to check its names: %w", err)
		}
		if !isGenericContainerName(container.Name) {
			originalNames = append(originalNames, container.Name)
		}
		if containerReference, isContainerMode := strings.CutPrefix(container.NetworkMode, containerNetworkModePrefix); isContainerMode {
			if !isGenericContainerName(containerReference) && !containerIDPattern.MatchString(containerReference) {
				originalNames = append(originalNames, container.NetworkMode)
			}
		} else if container.NetworkMode != "" && container.NetworkMode != "default" && !isGenericNetworkName(container.NetworkMode) {
			originalNames = append(originalNames, container.NetworkMode)
		}
		for networkName := range container.Networks {
			if !isGenericNetworkName(networkName) {
				originalNames = append(originalNames, networkName)
			}
		}
		_, err = container.ProxyEnvironment.MapValues(func(proxyURL string) (string, error) {
			parseableURL := proxyURL
			if !strings.Contains(proxyURL, "://") {
				parseableURL = "//" + proxyURL
			}
			parsedURL, err := url.Parse(parseableURL)
			if err != nil {
				return "", fmt.Errorf("proxy URL %q: %w", proxyURL, err)
			}
			host := parsedURL.Hostname()
			if _, err := netip.ParseAddr(host); err != nil && host != "" && host != "localhost" && !isGenericContainerName(host) && !matchesFormat(host, proxyHostNameFormat) {
				originalNames = append(originalNames, host)
			}
			return proxyURL, nil
		})
		if err != nil {
			return nil, fmt.Errorf("can't check its proxy host names: %w", err)
		}

	case filepath.Ext(fileName) == ".csv":
		ownerRecords := csv.NewReader(bytes.NewReader(contents))
		ownerRecords.FieldsPerRecord = 4
		records, err := ownerRecords.ReadAll()
		if err != nil {
			return nil, fmt.Errorf("can't be read as a DB-IP network-owner database to check its names: %w", err)
		}
		for _, record := range records {
			if !matchesFormat(record[3], networkOwnerNameFormat) {
				originalNames = append(originalNames, record[3])
			}
		}

	default:
		return nil, fmt.Errorf("is a kind of file the fixture guard doesn't know: add a case to originalNamesIn that reads the names it holds, or none if it holds none")
	}
	return originalNames, nil
}

func isGenericContainerName(containerName string) bool {
	return matchesFormat(containerName, appContainerNameFormat) || matchesFormat(containerName, vpnContainerNameFormat)
}

func isGenericNetworkName(networkName string) bool {
	return networkName == "bridge" || networkName == "host" || networkName == "none" || matchesFormat(networkName, networkNameFormat)
}

func matchesFormat(name, format string) bool {
	var number uint64
	_, err := fmt.Sscanf(name, format, &number)
	return err == nil && fmt.Sprintf(format, number) == name
}
