package attribution

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"maps"
	"net/netip"
	"slices"

	"github.com/desruc/wayout/internal/conntrack"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/ipclass"
	"github.com/desruc/wayout/internal/procfs"
)

type Connection struct {
	Namespace        inventory.Namespace
	Direction        Direction
	Client           inventory.Namespace
	Protocol         conntrack.Protocol
	Original         conntrack.Tuple
	DestinationClass DestinationClass
}

type Direction string

const (
	Outgoing              Direction = "outgoing"
	IncomingFromContainer Direction = "incoming from container"
)

type DestinationClass string

const (
	SameHost DestinationClass = "same host"
	Private  DestinationClass = "private"
	Public   DestinationClass = "public"
)

func Read(procRoot string, containerInventory inventory.Inventory, logger *slog.Logger) ([]Connection, error) {
	containerAddresses := namespacesByAddress(containerInventory)

	hostTable, err := procfs.ReadConntrack(procRoot, hostPID)
	if err != nil {
		return nil, fmt.Errorf("read the host's connection table at PID %d: %w", hostPID, err)
	}
	connections := hostTableConnections(hostTable.Entries, containerAddresses)

	for _, container := range containerInventory.Containers {
		if container.Namespace.Kind != inventory.OwnNamespace {
			continue
		}
		table, err := procfs.ReadConntrack(procRoot, container.PID)
		if errors.Is(err, fs.ErrNotExist) {
			logger.Warn("skipped the connections of a container that stopped while Wayout read them", "container", container.Name, "pid", container.PID, "error", err)
			continue
		}
		if err != nil {
			return nil, fmt.Errorf("read the connection table of container %s at PID %d: %w", container.Name, container.PID, err)
		}
		connections = append(connections, containerConnections(container, table.Entries, containerAddresses)...)
	}
	return withoutDuplicates(connections), nil
}

const hostPID = 1

func namespacesByAddress(containerInventory inventory.Inventory) map[netip.Addr]inventory.Namespace {
	containerAddresses := map[netip.Addr]inventory.Namespace{}
	for _, container := range containerInventory.Containers {
		for _, address := range container.Addresses {
			containerAddresses[address] = container.Namespace
		}
	}
	return containerAddresses
}

func hostTableConnections(entries []conntrack.Entry, containerAddresses map[netip.Addr]inventory.Namespace) []Connection {
	var connections []Connection
	for _, entry := range entries {
		source := entry.Original.Source.Addr()
		if containerNamespace, fromContainer := containerAddresses[source]; fromContainer {
			if _, toContainer := containerAddresses[entry.Original.Destination.Addr()]; !toContainer {
				connections = append(connections, newConnection(containerNamespace, Outgoing, inventory.Namespace{}, entry, containerAddresses))
			}
			continue
		}
		if !ipclass.IsPublic(entry.Original.Destination.Addr()) || entry.Reply.Destination.Addr() != source || entry.Reply.Source.Addr() != entry.Original.Destination.Addr() {
			continue
		}
		connections = append(connections, newConnection(inventory.Namespace{Kind: inventory.HostNamespace}, Outgoing, inventory.Namespace{}, entry, containerAddresses))
	}
	return connections
}

func containerConnections(owner inventory.Container, entries []conntrack.Entry, containerAddresses map[netip.Addr]inventory.Namespace) []Connection {
	ownAddresses := slices.Collect(maps.Values(owner.Addresses))
	isVPN := owner.IsVPN()

	var connections []Connection
	for _, entry := range entries {
		source := entry.Original.Source.Addr()
		if entry.Reply.Destination.Addr() != source {
			continue
		}
		switch {
		case slices.Contains(ownAddresses, source):
			connections = append(connections, newConnection(owner.Namespace, Outgoing, inventory.Namespace{}, entry, containerAddresses))
		case isVPN && slices.Contains(ownAddresses, entry.Original.Destination.Addr()):
			client, fromContainer := containerAddresses[source]
			if fromContainer && client != owner.Namespace {
				connections = append(connections, newConnection(owner.Namespace, IncomingFromContainer, client, entry, containerAddresses))
			}
		}
	}
	return connections
}

func newConnection(namespace inventory.Namespace, direction Direction, client inventory.Namespace, entry conntrack.Entry, containerAddresses map[netip.Addr]inventory.Namespace) Connection {
	destination := entry.Original.Destination.Addr()
	_, toContainer := containerAddresses[destination]
	destinationClass := Public
	switch {
	case toContainer || destination.IsLoopback():
		destinationClass = SameHost
	case !ipclass.IsPublic(destination):
		destinationClass = Private
	}
	return Connection{
		Namespace:        namespace,
		Direction:        direction,
		Client:           client,
		Protocol:         entry.Protocol,
		Original:         entry.Original,
		DestinationClass: destinationClass,
	}
}

func withoutDuplicates(connections []Connection) []Connection {
	seen := map[Connection]bool{}
	var uniqueConnections []Connection
	for _, connection := range connections {
		if !seen[connection] {
			seen[connection] = true
			uniqueConnections = append(uniqueConnections, connection)
		}
	}
	return uniqueConnections
}
