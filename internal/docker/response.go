package docker

import (
	"encoding/json"
	"net/netip"
	"strings"
)

func MarshalContainerList(containerIDs []string) ([]byte, error) {
	response := make([]containerSummaryResponse, 0, len(containerIDs))
	for _, containerID := range containerIDs {
		response = append(response, containerSummaryResponse{ID: containerID})
	}
	return marshalResponse(response)
}

func MarshalContainer(container Container) ([]byte, error) {
	return marshalResponse(newContainerResponse(container))
}

func MarshalNetworks(networks []Network) ([]byte, error) {
	response := make(networkListResponse, 0, len(networks))
	for _, network := range networks {
		response = append(response, newNetworkResponse(network))
	}
	return marshalResponse(response)
}

func UnmarshalContainerList(data []byte) ([]string, error) {
	var response containerListResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, err
	}
	return response.containerIDs(), nil
}

func UnmarshalContainer(data []byte) (Container, error) {
	var response containerResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return Container{}, err
	}
	return response.container(), nil
}

func UnmarshalNetworks(data []byte) ([]Network, error) {
	var response networkListResponse
	if err := json.Unmarshal(data, &response); err != nil {
		return nil, err
	}
	return response.networks(), nil
}

type containerListResponse []containerSummaryResponse

type containerSummaryResponse struct {
	ID string `json:"Id"`
}

func (response containerListResponse) containerIDs() []string {
	containerIDs := make([]string, 0, len(response))
	for _, container := range response {
		containerIDs = append(containerIDs, container.ID)
	}
	return containerIDs
}

type containerResponse struct {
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

func newContainerResponse(container Container) containerResponse {
	var response containerResponse
	response.ID = container.ID
	response.Name = "/" + container.Name
	response.State.Status = container.Status
	response.State.Pid = container.PID
	response.HostConfig.NetworkMode = container.NetworkMode
	response.Config.Env = container.ProxyEnvironment
	response.NetworkSettings.Networks = container.Networks
	return response
}

func (response containerResponse) container() Container {
	return Container{
		ID:               response.ID,
		Name:             strings.TrimPrefix(response.Name, "/"),
		Status:           response.State.Status,
		PID:              response.State.Pid,
		NetworkMode:      response.HostConfig.NetworkMode,
		Networks:         response.NetworkSettings.Networks,
		ProxyEnvironment: response.Config.Env,
	}
}

type networkListResponse []networkResponse

func (response networkListResponse) networks() []Network {
	networks := make([]Network, 0, len(response))
	for _, network := range response {
		networks = append(networks, network.network())
	}
	return networks
}

type networkResponse struct {
	Name     string
	Driver   string
	Internal bool
	IPAM     struct {
		Config []ipamConfigResponse
	}
}

type ipamConfigResponse struct {
	Subnet netip.Prefix
}

func newNetworkResponse(network Network) networkResponse {
	response := networkResponse{Name: network.Name, Driver: network.Driver, Internal: network.Internal}
	for _, subnet := range network.Subnets {
		response.IPAM.Config = append(response.IPAM.Config, ipamConfigResponse{Subnet: subnet})
	}
	return response
}

func (response networkResponse) network() Network {
	var subnets []netip.Prefix
	for _, ipamConfig := range response.IPAM.Config {
		subnets = append(subnets, ipamConfig.Subnet)
	}
	return Network{
		Name:     response.Name,
		Driver:   response.Driver,
		Internal: response.Internal,
		Subnets:  subnets,
	}
}

func marshalResponse(response any) ([]byte, error) {
	encoded, err := json.MarshalIndent(response, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(encoded, '\n'), nil
}
