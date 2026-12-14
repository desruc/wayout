package docker

import (
	"context"
	"net/http"
	"net/netip"
	"reflect"
	"testing"
)

func TestMarshalledResponsesDecodeToTheSameValues(t *testing.T) {
	containers := []Container{
		{
			ID:          vpn1ContainerID,
			Name:        "vpn-1",
			Status:      "running",
			PID:         1100,
			NetworkMode: "net-1",
			Networks: map[string]NetworkEndpoint{
				"net-1": {IPv4Address: netip.MustParseAddr("172.18.0.2")},
				"net-2": {IPv4Address: netip.MustParseAddr("172.19.0.2")},
			},
			ProxyEnvironment: ProxyEnvironment{
				HTTPProxy:           "http://proxy-1:3128",
				HTTPSProxy:          "proxy-1:3128",
				AllProxy:            "socks5h://proxy-1:1080",
				HTTPProxyLowercase:  "http://proxy-1:3128",
				HTTPSProxyLowercase: "proxy-1:3128",
				AllProxyLowercase:   "socks5://proxy-1:1080",
			},
		},
		{
			ID:          app1ContainerID,
			Name:        "app-1",
			Status:      "running",
			PID:         1190,
			NetworkMode: "container:" + vpn1ContainerID,
			Networks:    map[string]NetworkEndpoint{},
		},
		{
			ID:          app2ContainerID,
			Name:        "app-2",
			Status:      "exited",
			NetworkMode: "net-1",
			Networks:    map[string]NetworkEndpoint{"net-1": {}},
		},
	}
	networks := []Network{
		{Name: "bridge", Driver: "bridge", Subnets: []netip.Prefix{netip.MustParsePrefix("172.17.0.0/16")}},
		{Name: "host", Driver: "host"},
		{Name: "net-1", Driver: "bridge", Internal: true, Subnets: []netip.Prefix{
			netip.MustParsePrefix("172.18.0.0/16"),
			netip.MustParsePrefix("fd00:18::/64"),
		}},
	}

	routes := http.NewServeMux()
	containerIDs := make([]string, 0, len(containers))
	for _, container := range containers {
		containerIDs = append(containerIDs, container.ID)
		serveMarshalled(t, routes, "GET /v1.44/containers/"+container.ID+"/json", func() ([]byte, error) { return MarshalContainer(container) })
	}
	serveMarshalled(t, routes, "GET /v1.44/containers/json", func() ([]byte, error) { return MarshalContainerList(containerIDs) })
	serveMarshalled(t, routes, "GET /v1.44/networks", func() ([]byte, error) { return MarshalNetworks(networks) })
	client := NewClient(startDaemon(t, "tcp", routes))
	ctx := context.Background()

	decodedContainerIDs, err := client.ListContainerIDs(ctx)
	if err != nil {
		t.Fatalf("ListContainerIDs: %v", err)
	}
	if !reflect.DeepEqual(decodedContainerIDs, containerIDs) {
		t.Errorf("ListContainerIDs = %v, want %v", decodedContainerIDs, containerIDs)
	}

	for _, container := range containers {
		decodedContainer, err := client.InspectContainer(ctx, container.ID)
		if err != nil {
			t.Fatalf("InspectContainer: %v", err)
		}
		if !reflect.DeepEqual(decodedContainer, container) {
			t.Errorf("InspectContainer =\n%+v\nwant\n%+v", decodedContainer, container)
		}
	}

	decodedNetworks, err := client.ListNetworks(ctx)
	if err != nil {
		t.Fatalf("ListNetworks: %v", err)
	}
	if !reflect.DeepEqual(decodedNetworks, networks) {
		t.Errorf("ListNetworks =\n%+v\nwant\n%+v", decodedNetworks, networks)
	}

	if unmarshalledContainerIDs := unmarshal(t, MarshalContainerList, containerIDs, UnmarshalContainerList); !reflect.DeepEqual(unmarshalledContainerIDs, containerIDs) {
		t.Errorf("UnmarshalContainerList = %v, want %v", unmarshalledContainerIDs, containerIDs)
	}
	for _, container := range containers {
		if unmarshalledContainer := unmarshal(t, MarshalContainer, container, UnmarshalContainer); !reflect.DeepEqual(unmarshalledContainer, container) {
			t.Errorf("UnmarshalContainer =\n%+v\nwant\n%+v", unmarshalledContainer, container)
		}
	}
	if unmarshalledNetworks := unmarshal(t, MarshalNetworks, networks, UnmarshalNetworks); !reflect.DeepEqual(unmarshalledNetworks, networks) {
		t.Errorf("UnmarshalNetworks =\n%+v\nwant\n%+v", unmarshalledNetworks, networks)
	}
}

func unmarshal[Value any](t *testing.T, marshal func(Value) ([]byte, error), value Value, unmarshal func([]byte) (Value, error)) Value {
	encoded, err := marshal(value)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	decoded, err := unmarshal(encoded)
	if err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	return decoded
}

func serveMarshalled(t *testing.T, routes *http.ServeMux, pattern string, marshal func() ([]byte, error)) {
	responseBody, err := marshal()
	if err != nil {
		t.Fatalf("%s: marshal: %v", pattern, err)
	}
	routes.HandleFunc(pattern, func(writer http.ResponseWriter, _ *http.Request) {
		_, _ = writer.Write(responseBody)
	})
}
