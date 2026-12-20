package namer

import "net/netip"

type Namer interface {
	NetworkOwner(address netip.Addr) (NetworkOwner, bool)
}

type NetworkOwner struct {
	ASNumber uint32
	Name     string
}

type Unnamed struct{}

func (Unnamed) NetworkOwner(netip.Addr) (NetworkOwner, bool) {
	return NetworkOwner{}, false
}
