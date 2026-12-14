package docker

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/desruc/wayout/internal/config"
)

const (
	app1ContainerID = "75e2f9bca6a97403fcd7acd33f27a7365c0390c2311d06cd16c1fff29b0ff071"
	app2ContainerID = "c581492dd73a209465fe52e7a539344c2fcf052478b9593261e15a5c740bbfed"
	vpn1ContainerID = "29965e2715a3d15f7b324dcc6810dbb7329a29efb9ab0c3a049f5dcbd60202e8"
)

func TestClient(t *testing.T) {
	for _, network := range []string{"unix", "tcp"} {
		t.Run(network, func(t *testing.T) {
			client := NewClient(startDaemon(t, network, recordedDaemon(t)))
			ctx := context.Background()

			containerIDs, err := client.ListContainerIDs(ctx)
			if err != nil {
				t.Fatalf("ListContainerIDs: %v", err)
			}
			if want := []string{app2ContainerID, app1ContainerID, vpn1ContainerID}; !reflect.DeepEqual(containerIDs, want) {
				t.Errorf("ListContainerIDs = %v, want %v", containerIDs, want)
			}

			app1Container, err := client.InspectContainer(ctx, app1ContainerID)
			if err != nil {
				t.Fatalf("InspectContainer: %v", err)
			}
			wantApp1Container := Container{
				ID:          app1ContainerID,
				Name:        "app-1",
				Status:      "running",
				PID:         1190,
				NetworkMode: "container:" + vpn1ContainerID,
				Networks:    map[string]NetworkEndpoint{},
			}
			if !reflect.DeepEqual(app1Container, wantApp1Container) {
				t.Errorf("InspectContainer =\n%+v\nwant\n%+v", app1Container, wantApp1Container)
			}

			app2Container, err := client.InspectContainer(ctx, app2ContainerID)
			if err != nil {
				t.Fatalf("InspectContainer: %v", err)
			}
			wantApp2Container := Container{
				ID:               app2ContainerID,
				Name:             "app-2",
				Status:           "running",
				PID:              1235,
				NetworkMode:      "network-1",
				Networks:         map[string]NetworkEndpoint{"network-1": {IPv4Address: netip.MustParseAddr("172.18.0.3")}},
				ProxyEnvironment: ProxyEnvironment{HTTPProxy: "http://vpn-1:8888"},
			}
			if !reflect.DeepEqual(app2Container, wantApp2Container) {
				t.Errorf("InspectContainer =\n%+v\nwant\n%+v", app2Container, wantApp2Container)
			}

			networks, err := client.ListNetworks(ctx)
			if err != nil {
				t.Fatalf("ListNetworks: %v", err)
			}
			wantNetworks := []Network{
				{Name: "bridge", Driver: "bridge", Subnets: []netip.Prefix{netip.MustParsePrefix("172.17.0.0/16")}},
				{Name: "host", Driver: "host"},
				{Name: "none", Driver: "null"},
				{Name: "network-1", Driver: "bridge", Subnets: []netip.Prefix{netip.MustParsePrefix("172.18.0.0/16")}},
			}
			if !reflect.DeepEqual(networks, wantNetworks) {
				t.Errorf("ListNetworks =\n%+v\nwant\n%+v", networks, wantNetworks)
			}
		})
	}
}

func TestInspectContainerDropsSecrets(t *testing.T) {
	client := NewClient(startDaemon(t, "tcp", recordedDaemon(t)))

	container, err := client.InspectContainer(context.Background(), app2ContainerID)
	if err != nil {
		t.Fatalf("InspectContainer: %v", err)
	}

	decoded := fmt.Sprintf("%#v", container)
	for _, secret := range []string{"API_KEY", "fake-secret", "user:secret", "no_proxy", "PATH"} {
		if strings.Contains(decoded, secret) {
			t.Errorf("decoded container contains %q: %s", secret, decoded)
		}
	}
}

func TestClientReportsDaemonErrors(t *testing.T) {
	tests := []struct {
		name         string
		status       int
		responseBody string
		wantError    string
	}{
		{
			"daemon older than Docker 25",
			http.StatusBadRequest,
			`{"message":"client version 1.44 is too new. Maximum supported API version is 1.43"}`,
			"Wayout needs Docker 25 or later (API 1.44)",
		},
		{
			"missing container",
			http.StatusNotFound,
			`{"message":"No such container: app-3"}`,
			"GET /containers/app-3/json: 404 Not Found: No such container: app-3",
		},
		{
			"filtering proxy denies the request",
			http.StatusForbidden,
			"<html><body><h1>403 Forbidden</h1></body></html>\n",
			"GET /containers/app-3/json: 403 Forbidden: <html><body><h1>403 Forbidden</h1></body></html>",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			daemon := http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
				writer.WriteHeader(test.status)
				_, _ = writer.Write([]byte(test.responseBody))
			})
			client := NewClient(startDaemon(t, "tcp", daemon))

			_, err := client.InspectContainer(context.Background(), "app-3")
			if err == nil || !strings.Contains(err.Error(), test.wantError) {
				t.Errorf("InspectContainer error = %v, want it to contain %q", err, test.wantError)
			}
		})
	}
}

func recordedDaemon(t *testing.T) http.Handler {
	routes := http.NewServeMux()
	serveRecording := func(pattern, recordingName string) {
		routes.HandleFunc(pattern, func(writer http.ResponseWriter, request *http.Request) {
			if pattern == "GET /v1.44/containers/json" && request.URL.Query().Get("all") != "true" {
				t.Errorf("GET %s: want all=true so stopped containers are listed", request.URL)
			}
			http.ServeFile(writer, request, filepath.Join("testdata", recordingName))
		})
	}
	serveRecording("GET /v1.44/containers/json", "containers.json")
	serveRecording("GET /v1.44/containers/"+app1ContainerID+"/json", "container-app-1.json")
	serveRecording("GET /v1.44/containers/"+app2ContainerID+"/json", "container-app-2.json")
	serveRecording("GET /v1.44/networks", "networks.json")
	return routes
}

func startDaemon(t *testing.T, network string, daemon http.Handler) config.DockerEndpoint {
	server := httptest.NewUnstartedServer(daemon)
	if network == "unix" {
		socketDirectory, err := os.MkdirTemp("", "docker")
		if err != nil {
			t.Fatalf("MkdirTemp: %v", err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(socketDirectory) })

		socketListener, err := net.Listen("unix", filepath.Join(socketDirectory, "docker.sock"))
		if err != nil {
			t.Fatalf("Listen: %v", err)
		}
		_ = server.Listener.Close()
		server.Listener = socketListener
	}
	server.Start()
	t.Cleanup(server.Close)
	return config.DockerEndpoint{Network: network, Address: server.Listener.Addr().String()}
}
