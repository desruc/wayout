package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"

	"github.com/desruc/wayout/internal/config"
)

const apiVersion = "1.44"

type Client struct {
	httpClient *http.Client
}

type Container struct {
	ID               string
	Name             string
	Status           string
	PID              int
	NetworkMode      string
	Networks         map[string]NetworkEndpoint
	ProxyEnvironment ProxyEnvironment
}

type NetworkEndpoint struct {
	IPv4Address netip.Addr `json:"IPAddress"`
	IPv6Address netip.Addr `json:"GlobalIPv6Address"`
}

type Network struct {
	Name     string
	Driver   string
	Internal bool
	Subnets  []netip.Prefix
}

func NewClient(endpoint config.DockerEndpoint) *Client {
	dialer := &net.Dialer{}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialer.DialContext(ctx, endpoint.Network, endpoint.Address)
		},
	}
	return &Client{httpClient: &http.Client{Transport: transport}}
}

func (client *Client) ListContainerIDs(ctx context.Context) ([]string, error) {
	var response []struct {
		ID string `json:"Id"`
	}
	if err := client.get(ctx, "/containers/json?all=true", &response); err != nil {
		return nil, err
	}

	containerIDs := make([]string, 0, len(response))
	for _, container := range response {
		containerIDs = append(containerIDs, container.ID)
	}
	return containerIDs, nil
}

func (client *Client) InspectContainer(ctx context.Context, containerID string) (Container, error) {
	var response struct {
		ID    string `json:"Id"`
		Name  string
		State struct {
			Status string
			Pid    int
		}
		HostConfig struct {
			NetworkMode string
		}
		Config struct {
			Env ProxyEnvironment
		}
		NetworkSettings struct {
			Networks map[string]NetworkEndpoint
		}
	}
	if err := client.get(ctx, "/containers/"+url.PathEscape(containerID)+"/json", &response); err != nil {
		return Container{}, err
	}

	return Container{
		ID:               response.ID,
		Name:             strings.TrimPrefix(response.Name, "/"),
		Status:           response.State.Status,
		PID:              response.State.Pid,
		NetworkMode:      response.HostConfig.NetworkMode,
		Networks:         response.NetworkSettings.Networks,
		ProxyEnvironment: response.Config.Env,
	}, nil
}

func (client *Client) ListNetworks(ctx context.Context) ([]Network, error) {
	var response []struct {
		Name     string
		Driver   string
		Internal bool
		IPAM     struct {
			Config []struct {
				Subnet netip.Prefix
			}
		}
	}
	if err := client.get(ctx, "/networks", &response); err != nil {
		return nil, err
	}

	networks := make([]Network, 0, len(response))
	for _, network := range response {
		var subnets []netip.Prefix
		for _, ipamConfig := range network.IPAM.Config {
			subnets = append(subnets, ipamConfig.Subnet)
		}
		networks = append(networks, Network{
			Name:     network.Name,
			Driver:   network.Driver,
			Internal: network.Internal,
			Subnets:  subnets,
		})
	}
	return networks, nil
}

func (client *Client) get(ctx context.Context, path string, response any) error {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/v"+apiVersion+path, nil)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}

	httpResponse, err := client.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("GET %s: %w", path, err)
	}
	defer httpResponse.Body.Close()

	if httpResponse.StatusCode != http.StatusOK {
		return fmt.Errorf("GET %s: %w", path, readDaemonError(httpResponse))
	}
	if err := json.NewDecoder(httpResponse.Body).Decode(response); err != nil {
		return fmt.Errorf("GET %s: decode response: %w", path, err)
	}
	return nil
}

func readDaemonError(response *http.Response) error {
	body, err := io.ReadAll(io.LimitReader(response.Body, 64<<10))
	if err != nil {
		return fmt.Errorf("%s: read error body: %w", response.Status, err)
	}

	message := strings.TrimSpace(string(body))
	var daemonError struct {
		Message string
	}
	if json.Unmarshal(body, &daemonError) == nil && daemonError.Message != "" {
		message = daemonError.Message
	}

	if response.StatusCode == http.StatusBadRequest && strings.HasPrefix(message, "client version "+apiVersion+" is too new") {
		return fmt.Errorf("the Docker daemon is too old: Wayout needs Docker 25 or later (API %s), and the daemon said %q", apiVersion, message)
	}
	return fmt.Errorf("%s: %s", response.Status, message)
}
