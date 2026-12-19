package collector

import (
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/desruc/wayout/internal/aggregate"
	"github.com/desruc/wayout/internal/attribution"
	"github.com/desruc/wayout/internal/inventory"
	"github.com/desruc/wayout/internal/netdev"
	"github.com/desruc/wayout/internal/procfs"
)

type Sampler interface {
	Sample(containerInventory inventory.Inventory) (aggregate.Sample, error)
}

type procSampler struct {
	procRoot string
	logger   *slog.Logger
}

func (sampler procSampler) Sample(containerInventory inventory.Inventory) (aggregate.Sample, error) {
	sampleTime := time.Now()
	interfacesByNamespace := map[inventory.Namespace][]netdev.Interface{}
	for _, container := range containerInventory.Containers {
		if container.Namespace.Kind != inventory.OwnNamespace {
			continue
		}
		interfaces, err := procfs.ReadNetDev(sampler.procRoot, container.PID)
		if errors.Is(err, fs.ErrNotExist) {
			sampler.logger.Warn("skipped the traffic of a container that stopped while Wayout read it", "container", container.Name, "pid", container.PID, "error", err)
			continue
		}
		if err != nil {
			return aggregate.Sample{}, fmt.Errorf("read the interfaces of container %s at PID %d: %w", container.Name, container.PID, err)
		}
		interfacesByNamespace[container.Namespace] = interfaces
	}

	connections, err := attribution.Read(sampler.procRoot, containerInventory, sampler.logger)
	if err != nil {
		return aggregate.Sample{}, err
	}
	return aggregate.Sample{Time: sampleTime, InterfacesByNamespace: interfacesByNamespace, Connections: connections}, nil
}
