package netdev

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
)

type Interface struct {
	Name               string
	ReceivedBytes      uint64
	ReceivedPackets    uint64
	TransmittedBytes   uint64
	TransmittedPackets uint64
}

func Parse(reader io.Reader) ([]Interface, error) {
	scanner := bufio.NewScanner(reader)

	for _, wantHeaderLine := range headerLines {
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return nil, err
			}
			return nil, errors.New("missing the /proc/net/dev header")
		}
		if scanner.Text() != wantHeaderLine {
			return nil, fmt.Errorf("want the /proc/net/dev header, got %q", scanner.Text())
		}
	}

	var interfaces []Interface
	for lineNumber := len(headerLines) + 1; scanner.Scan(); lineNumber++ {
		networkInterface, err := parseInterfaceLine(scanner.Text())
		if err != nil {
			return nil, fmt.Errorf("line %d: %w", lineNumber, err)
		}
		interfaces = append(interfaces, networkInterface)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return interfaces, nil
}

func (networkInterface Interface) IsTunnel() bool {
	// Once the ipip module is loaded, the kernel can create its fallback IPIP
	// device tunl0 in every network namespace, so it says nothing about a VPN.
	if networkInterface.Name == "tunl0" {
		return false
	}
	return strings.HasPrefix(networkInterface.Name, "tun") || strings.HasPrefix(networkInterface.Name, "wg")
}

var headerLines = [...]string{
	"Inter-|   Receive                                                |  Transmit",
	" face |bytes    packets errs drop fifo frame compressed multicast|bytes    packets errs drop fifo colls carrier compressed",
}

const (
	receivedBytesField      = 0
	receivedPacketsField    = 1
	transmittedBytesField   = 8
	transmittedPacketsField = 9
	counterFieldCount       = 16
)

func parseInterfaceLine(line string) (Interface, error) {
	namePart, countersPart, hasColon := strings.Cut(line, ":")
	interfaceName := strings.TrimSpace(namePart)
	if !hasColon || interfaceName == "" {
		return Interface{}, fmt.Errorf("want an interface name followed by a colon, got %q", line)
	}

	counterFields := strings.Fields(countersPart)
	if len(counterFields) != counterFieldCount {
		return Interface{}, fmt.Errorf("interface %s: want %d counters, got %d", interfaceName, counterFieldCount, len(counterFields))
	}

	counters := make([]uint64, counterFieldCount)
	for fieldIndex, counterField := range counterFields {
		counter, err := strconv.ParseUint(counterField, 10, 64)
		if err != nil {
			return Interface{}, fmt.Errorf("interface %s: counter %d is %q, want an unsigned integer", interfaceName, fieldIndex+1, counterField)
		}
		counters[fieldIndex] = counter
	}

	return Interface{
		Name:               interfaceName,
		ReceivedBytes:      counters[receivedBytesField],
		ReceivedPackets:    counters[receivedPacketsField],
		TransmittedBytes:   counters[transmittedBytesField],
		TransmittedPackets: counters[transmittedPacketsField],
	}, nil
}
