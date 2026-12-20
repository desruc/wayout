package namer

import (
	"cmp"
	"compress/gzip"
	"encoding/binary"
	"encoding/csv"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/desruc/wayout/internal/ipclass"
)

const DBIPPath = "/usr/share/wayout/dbip-asn-lite.csv.gz"

type DBIP struct {
	ranges []ownedRange
	owners []NetworkOwner
}

type ownedRange struct {
	first, last uint32
	ownerIndex  uint32
}

func OpenDBIP(path string) (*DBIP, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = file.Close() }()
	decompressed, err := gzip.NewReader(file)
	if err != nil {
		return nil, fmt.Errorf("%s isn't gzip-compressed: %w", path, err)
	}
	database, err := ReadDBIP(decompressed)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return database, nil
}

func ReadDBIP(reader io.Reader) (*DBIP, error) {
	records := csv.NewReader(reader)
	records.FieldsPerRecord = 4
	records.ReuseRecord = true

	database := &DBIP{}
	ownerIndexes := map[NetworkOwner]uint32{}
	for {
		record, err := records.Read()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		line, _ := records.FieldPos(0)
		first, err := netip.ParseAddr(record[0])
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		last, err := netip.ParseAddr(record[1])
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", line, err)
		}
		if first.Is4() != last.Is4() {
			return nil, fmt.Errorf("line %d: range from %s to %s mixes IPv4 and IPv6", line, record[0], record[1])
		}
		if !first.Is4() {
			continue
		}
		asNumber, err := strconv.ParseUint(record[2], 10, 32)
		if err != nil {
			return nil, fmt.Errorf("line %d: AS number: %w", line, err)
		}
		if record[3] == "" {
			return nil, fmt.Errorf("line %d: no owner name", line)
		}

		parsedRange := ownedRange{first: ipv4Number(first), last: ipv4Number(last)}
		if parsedRange.first > parsedRange.last {
			return nil, fmt.Errorf("line %d: range from %s to %s ends before it starts", line, record[0], record[1])
		}
		if len(database.ranges) > 0 && parsedRange.first <= database.ranges[len(database.ranges)-1].last {
			return nil, fmt.Errorf("line %d: range from %s overlaps or comes before the one above it, so the ranges aren't in order", line, record[0])
		}
		owner := NetworkOwner{ASNumber: uint32(asNumber), Name: record[3]}
		ownerIndex, known := ownerIndexes[owner]
		if !known {
			owner.Name = strings.Clone(owner.Name)
			ownerIndex = uint32(len(database.owners))
			ownerIndexes[owner] = ownerIndex
			database.owners = append(database.owners, owner)
		}
		parsedRange.ownerIndex = ownerIndex
		database.ranges = append(database.ranges, parsedRange)
	}
	if len(database.ranges) == 0 {
		return nil, errors.New("holds no IPv4 ranges")
	}
	database.ranges = slices.Clone(database.ranges)
	database.owners = slices.Clone(database.owners)
	return database, nil
}

func (database *DBIP) NetworkOwner(address netip.Addr) (NetworkOwner, bool) {
	address = address.Unmap()
	if !address.Is4() || !ipclass.IsPublic(address) {
		return NetworkOwner{}, false
	}
	number := ipv4Number(address)
	index, _ := slices.BinarySearchFunc(database.ranges, number, func(candidate ownedRange, number uint32) int {
		return cmp.Compare(candidate.last, number)
	})
	if index == len(database.ranges) || database.ranges[index].first > number {
		return NetworkOwner{}, false
	}
	return database.owners[database.ranges[index].ownerIndex], true
}

func (database *DBIP) RangeCount() int {
	return len(database.ranges)
}

func ipv4Number(address netip.Addr) uint32 {
	octets := address.As4()
	return binary.BigEndian.Uint32(octets[:])
}
