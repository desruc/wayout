package inventory

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/docker"
)

const fixtureFolder = "../../testdata/snapshots/server-1"

func TestReadFixture(t *testing.T) {
	inventory, err := Read(context.Background(), fixtureDockerClient(t), filepath.Join(fixtureFolder, "proc"), discardLogger)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}

	var containerNames, vpnNames, hostNames []string
	for _, container := range inventory.Containers {
		containerNames = append(containerNames, container.Name)
		if container.IsVPN() {
			vpnNames = append(vpnNames, container.Name)
		}
		switch container.Namespace {
		case Namespace{Kind: HostNamespace}:
			hostNames = append(hostNames, container.Name)
			if container.Interfaces != nil {
				t.Errorf("host-network container %s has interfaces %v, want none read", container.Name, container.Interfaces)
			}
		case Namespace{Kind: OwnNamespace, Owner: container.Name}:
		default:
			t.Errorf("container %s is in namespace %+v, want its own or the host's", container.Name, container.Namespace)
		}
	}

	if len(containerNames) != 19 || slices.Contains(containerNames, "app-3") {
		t.Errorf("containers = %v, want the 19 running ones, without app-3, which was only created", containerNames)
	}
	if !slices.Equal(vpnNames, []string{"vpn-1"}) {
		t.Errorf("VPN containers = %v, want [vpn-1]", vpnNames)
	}
	slices.Sort(hostNames)
	if !slices.Equal(hostNames, []string{"app-1", "app-4", "app-5"}) {
		t.Errorf("host-network containers = %v, want [app-1 app-4 app-5]", hostNames)
	}

	vpnIndex := slices.IndexFunc(inventory.Containers, func(container Container) bool { return container.Name == "vpn-1" })
	wantVPN := Container{
		ID:          fmt.Sprintf("%064x", 0x10),
		Name:        "vpn-1",
		NetworkMode: "network-3",
		Addresses:   map[string]netip.Addr{"network-3": netip.MustParseAddr("172.18.0.3")},
		PID:         14362,
		Namespace:   Namespace{Kind: OwnNamespace, Owner: "vpn-1"},
		Interfaces:  []string{"lo", "tunl0", "tun0", "eth0"},
	}
	if vpnIndex == -1 || !reflect.DeepEqual(inventory.Containers[vpnIndex], wantVPN) {
		t.Errorf("Read found vpn-1 as\n%+v\nwant\n%+v", inventory.Containers, wantVPN)
	}
}

func TestReadNamespaceAndVPN(t *testing.T) {
	tests := []struct {
		name          string
		containers    []docker.Container
		netDev        map[int][]string
		wantNamespace Namespace
		wantVPN       bool
	}{
		{
			name:          "VPN container with its tunnel up",
			containers:    []docker.Container{vpnContainer},
			netDev:        map[int][]string{100: vpnInterfaces},
			wantNamespace: Namespace{Kind: OwnNamespace, Owner: "vpn-1"},
			wantVPN:       true,
		},
		{
			name:          "VPN container with its tunnel down",
			containers:    []docker.Container{dockerContainer(1, "vpn-1", "network-1", 100)},
			netDev:        map[int][]string{100: {"lo", "tunl0", "eth0"}},
			wantNamespace: Namespace{Kind: OwnNamespace, Owner: "vpn-1"},
		},
		{
			name:          "container with a WireGuard interface",
			containers:    []docker.Container{dockerContainer(1, "app-1", "bridge", 100)},
			netDev:        map[int][]string{100: {"lo", "wg0", "eth0"}},
			wantNamespace: Namespace{Kind: OwnNamespace, Owner: "app-1"},
			wantVPN:       true,
		},
		{
			name:          "host-network container on a host with a tunnel",
			containers:    []docker.Container{dockerContainer(1, "app-1", "host", 100)},
			netDev:        map[int][]string{100: {"lo", "eth0", "wg0", "docker0"}},
			wantNamespace: Namespace{Kind: HostNamespace},
		},
		{
			name:          "container joining a VPN container by ID",
			containers:    []docker.Container{vpnContainer, dockerContainer(2, "app-1", "container:"+vpnContainer.ID, 200)},
			netDev:        map[int][]string{100: vpnInterfaces, 200: vpnInterfaces},
			wantNamespace: Namespace{Kind: SharedNamespace, Owner: "vpn-1"},
			wantVPN:       true,
		},
		{
			name:          "container joining a VPN container by name",
			containers:    []docker.Container{vpnContainer, dockerContainer(2, "app-1", "container:vpn-1", 200)},
			netDev:        map[int][]string{100: vpnInterfaces, 200: vpnInterfaces},
			wantNamespace: Namespace{Kind: SharedNamespace, Owner: "vpn-1"},
			wantVPN:       true,
		},
		{
			name: "container joining a container that joins a VPN container",
			containers: []docker.Container{
				vpnContainer,
				dockerContainer(2, "app-1", "container:vpn-1", 200),
				dockerContainer(3, "app-2", "container:app-1", 300),
			},
			netDev:        map[int][]string{100: vpnInterfaces, 200: vpnInterfaces, 300: vpnInterfaces},
			wantNamespace: Namespace{Kind: SharedNamespace, Owner: "vpn-1"},
			wantVPN:       true,
		},
		{
			name:          "container joining a VPN container that isn't running",
			containers:    []docker.Container{dockerContainer(1, "vpn-1", "network-1", 0), dockerContainer(2, "app-1", "container:vpn-1", 200)},
			netDev:        map[int][]string{200: {"lo", "tunl0"}},
			wantNamespace: Namespace{Kind: OwnNamespace, Owner: "app-1"},
		},
		{
			name:          "container joining a container that doesn't exist",
			containers:    []docker.Container{vpnContainer, dockerContainer(2, "app-1", "container:vpn-2", 200)},
			netDev:        map[int][]string{100: vpnInterfaces, 200: {"lo", "tunl0"}},
			wantNamespace: Namespace{Kind: OwnNamespace, Owner: "app-1"},
		},
		{
			name:          "container left in an old namespace after the VPN container it joined restarted",
			containers:    []docker.Container{vpnContainer, dockerContainer(2, "app-1", "container:vpn-1", 200)},
			netDev:        map[int][]string{100: vpnInterfaces, 200: {"lo", "tunl0"}},
			wantNamespace: Namespace{Kind: OwnNamespace, Owner: "app-1"},
		},
		{
			name:          "container joining a host-network container",
			containers:    []docker.Container{dockerContainer(1, "app-1", "host", 100), dockerContainer(2, "app-2", "container:app-1", 200)},
			netDev:        map[int][]string{100: {"lo", "eth0", "wg0"}, 200: {"lo", "eth0", "wg0"}},
			wantNamespace: Namespace{Kind: HostNamespace},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			procRoot := t.TempDir()
			for pid, interfaceNames := range test.netDev {
				writeNetDev(t, procRoot, pid, interfaceNames...)
			}

			inventory, err := Read(context.Background(), fakeDockerClient(t, test.containers, nil), procRoot, discardLogger)
			if err != nil {
				t.Fatalf("Read: %v", err)
			}
			container := findContainer(t, inventory, test.containers[len(test.containers)-1].Name)
			if container.Namespace != test.wantNamespace {
				t.Errorf("namespace = %+v, want %+v", container.Namespace, test.wantNamespace)
			}
			if container.IsVPN() != test.wantVPN {
				t.Errorf("IsVPN() = %v with interfaces %v, want %v", container.IsVPN(), container.Interfaces, test.wantVPN)
			}
			if container.Namespace.Kind == HostNamespace && container.Interfaces != nil {
				t.Errorf("host-network container has interfaces %v, want none read", container.Interfaces)
			}
		})
	}
}

func TestReadSkipsContainersThatStoppedBeforeTheirFilesWereRead(t *testing.T) {
	procRoot := t.TempDir()
	writeNetDev(t, procRoot, 200, "lo", "tunl0")
	writeNetDev(t, procRoot, 300, "lo", "eth0")
	containers := []docker.Container{
		vpnContainer,
		dockerContainer(2, "app-1", "container:vpn-1", 200),
		dockerContainer(3, "app-2", "bridge", 300),
	}

	inventory, err := Read(context.Background(), fakeDockerClient(t, containers, nil), procRoot, discardLogger)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if names := containerNames(inventory); !slices.Equal(names, []string{"app-1", "app-2"}) {
		t.Errorf("containers = %v, want [app-1 app-2]", names)
	}
	if want := []UnreadableContainer{{Name: "vpn-1", PID: vpnContainer.PID}}; !slices.Equal(inventory.UnreadableContainers, want) {
		t.Errorf("unreadable containers = %+v, want %+v", inventory.UnreadableContainers, want)
	}
	joiningContainer := findContainer(t, inventory, "app-1")
	if want := (Namespace{Kind: OwnNamespace, Owner: "app-1"}); joiningContainer.Namespace != want || joiningContainer.IsVPN() {
		t.Errorf("container joining a stopped VPN container is in namespace %+v with IsVPN() %v, want %+v and false", joiningContainer.Namespace, joiningContainer.IsVPN(), want)
	}
}

func TestReadSkipsContainersWhoseInitPIDChangedWhileItWasRead(t *testing.T) {
	procRoot := t.TempDir()
	writeNetDev(t, procRoot, 100, "lo", "tunl0", "eth0", "wg0", "docker0")
	writeNetDev(t, procRoot, 200, "lo", "eth0")
	exitedContainer := dockerContainer(1, "app-1", "bridge", 100)
	reusedPIDContainer := dockerContainer(2, "app-2", "bridge", 100)
	restartedContainer := dockerContainer(3, "app-3", "bridge", 200)
	containers := []docker.Container{exitedContainer, reusedPIDContainer, restartedContainer}
	reinspected := map[string]docker.Container{
		exitedContainer.ID:    dockerContainer(1, "app-1", "bridge", 0),
		restartedContainer.ID: dockerContainer(3, "app-3", "bridge", 300),
	}

	inventory, err := Read(context.Background(), fakeDockerClient(t, containers, reinspected), procRoot, discardLogger)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if names := containerNames(inventory); !slices.Equal(names, []string{"app-2"}) {
		t.Errorf("containers = %v, want only app-2, which still has PID 100", names)
	}
}

func TestReadKeepsProxyEnvironment(t *testing.T) {
	procRoot := t.TempDir()
	writeNetDev(t, procRoot, 100, "lo", "eth0")
	container := dockerContainer(1, "app-1", "bridge", 100)
	container.ProxyEnvironment = docker.ProxyEnvironment{HTTPProxy: "http://172.18.0.3:8888"}

	inventory, err := Read(context.Background(), fakeDockerClient(t, []docker.Container{container}, nil), procRoot, discardLogger)
	if err != nil {
		t.Fatalf("Read: %v", err)
	}
	if got := findContainer(t, inventory, "app-1").ProxyEnvironment; got != container.ProxyEnvironment {
		t.Errorf("proxy environment = %+v, want %+v", got, container.ProxyEnvironment)
	}
}

func TestReadFailsWhenTwoContainersKeepTheSameInitPID(t *testing.T) {
	procRoot := t.TempDir()
	writeNetDev(t, procRoot, 100, "lo", "eth0")
	containers := []docker.Container{
		dockerContainer(1, "app-1", "bridge", 100),
		dockerContainer(2, "app-2", "bridge", 100),
	}

	_, err := Read(context.Background(), fakeDockerClient(t, containers, nil), procRoot, discardLogger)
	if err == nil || !strings.Contains(err.Error(), "both report init PID 100") {
		t.Errorf("Read error = %v, want one saying both containers report init PID 100", err)
	}
}

func TestReadFailsOnInterfacesItCannotParse(t *testing.T) {
	procRoot := t.TempDir()
	writeFile(t, filepath.Join(procRoot, "100", "net", "dev"), "not a net/dev file\n")
	containers := []docker.Container{dockerContainer(1, "app-1", "bridge", 100)}

	if _, err := Read(context.Background(), fakeDockerClient(t, containers, nil), procRoot, discardLogger); err == nil {
		t.Errorf("Read succeeded on a malformed net/dev, want an error")
	}
}

var (
	discardLogger = slog.New(slog.DiscardHandler)
	vpnContainer  = dockerContainer(1, "vpn-1", "network-1", 100)
	vpnInterfaces = []string{"lo", "tunl0", "tun0", "eth0"}
)

func dockerContainer(idNumber int, name, networkMode string, pid int) docker.Container {
	container := docker.Container{
		ID:          fmt.Sprintf("%064x", idNumber),
		Name:        name,
		Status:      "exited",
		PID:         pid,
		NetworkMode: networkMode,
		Networks:    map[string]docker.NetworkEndpoint{},
	}
	if pid > 0 {
		container.Status = "running"
	}
	if networkMode != "host" && !strings.HasPrefix(networkMode, "container:") {
		container.Networks[networkMode] = docker.NetworkEndpoint{IPv4Address: netip.AddrFrom4([4]byte{172, 18, 0, byte(idNumber + 1)})}
	}
	return container
}

func findContainer(t *testing.T, inventory Inventory, containerName string) Container {
	t.Helper()
	index := slices.IndexFunc(inventory.Containers, func(container Container) bool { return container.Name == containerName })
	if index == -1 {
		t.Fatalf("containers = %v, want one named %s", containerNames(inventory), containerName)
	}
	return inventory.Containers[index]
}

func containerNames(inventory Inventory) []string {
	var names []string
	for _, container := range inventory.Containers {
		names = append(names, container.Name)
	}
	return names
}

func fixtureDockerClient(t *testing.T) *docker.Client {
	t.Helper()
	containerList, err := os.ReadFile(filepath.Join(fixtureFolder, "docker", "containers.json"))
	if err != nil {
		t.Fatal(err)
	}
	containerIDs, err := docker.UnmarshalContainerList(containerList)
	if err != nil {
		t.Fatal(err)
	}

	var containers []docker.Container
	for _, containerID := range containerIDs {
		encodedContainer, err := os.ReadFile(filepath.Join(fixtureFolder, "docker", "containers", containerID+".json"))
		if err != nil {
			t.Fatal(err)
		}
		container, err := docker.UnmarshalContainer(encodedContainer)
		if err != nil {
			t.Fatal(err)
		}
		containers = append(containers, container)
	}
	return fakeDockerClient(t, containers, nil)
}

func fakeDockerClient(t *testing.T, containers []docker.Container, reinspected map[string]docker.Container) *docker.Client {
	t.Helper()
	var containerIDs []string
	for _, container := range containers {
		containerIDs = append(containerIDs, container.ID)
	}

	var mutex sync.Mutex
	inspections := map[string]int{}
	routes := http.NewServeMux()
	routes.HandleFunc("GET /v1.44/containers/json", func(writer http.ResponseWriter, _ *http.Request) {
		containerList, err := docker.MarshalContainerList(containerIDs)
		writeResponse(t, writer, containerList, err)
	})
	routes.HandleFunc("GET /v1.44/containers/{id}/json", func(writer http.ResponseWriter, request *http.Request) {
		containerID := request.PathValue("id")
		mutex.Lock()
		inspections[containerID]++
		inspectionCount := inspections[containerID]
		mutex.Unlock()

		if later, changed := reinspected[containerID]; changed && inspectionCount > 1 {
			encodedContainer, err := docker.MarshalContainer(later)
			writeResponse(t, writer, encodedContainer, err)
			return
		}
		index := slices.IndexFunc(containers, func(container docker.Container) bool { return container.ID == containerID })
		if index == -1 {
			http.Error(writer, `{"message": "No such container"}`, http.StatusNotFound)
			return
		}
		encodedContainer, err := docker.MarshalContainer(containers[index])
		writeResponse(t, writer, encodedContainer, err)
	})

	server := httptest.NewServer(routes)
	t.Cleanup(server.Close)
	return docker.NewClient(config.DockerEndpoint{Network: "tcp", Address: server.Listener.Addr().String()})
}

func writeResponse(t *testing.T, writer http.ResponseWriter, body []byte, err error) {
	if err != nil {
		t.Errorf("encode fake Docker response: %v", err)
		http.Error(writer, err.Error(), http.StatusInternalServerError)
		return
	}
	_, _ = writer.Write(body)
}

func writeNetDev(t *testing.T, procRoot string, pid int, interfaceNames ...string) {
	t.Helper()
	contents := "Inter-|   Receive                                                |  Transmit\n" +
		" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed\n"
	for _, interfaceName := range interfaceNames {
		contents += fmt.Sprintf("%6s: 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0 0\n", interfaceName)
	}
	writeFile(t, filepath.Join(procRoot, strconv.Itoa(pid), "net", "dev"), contents)
}

func writeFile(t *testing.T, path, contents string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(contents), 0o644); err != nil {
		t.Fatal(err)
	}
}
