package conntrack

import (
	"net/netip"
	"slices"
	"strconv"
	"strings"
)

type Table struct {
	Entries   []Entry
	Skipped   int
	Malformed int
}

type Entry struct {
	Protocol  Protocol
	TCPState  TCPState
	Original  Tuple
	Reply     Tuple
	Unreplied bool
	Assured   bool
	Bytes     *ByteCounts
}

type Tuple struct {
	Source      netip.AddrPort
	Destination netip.AddrPort
	ICMP        ICMP
}

type ICMP struct {
	Type uint8
	Code uint8
	ID   uint16
}

type ByteCounts struct {
	Original uint64
	Reply    uint64
}

type Protocol string

const (
	ProtocolTCP  Protocol = "tcp"
	ProtocolUDP  Protocol = "udp"
	ProtocolICMP Protocol = "icmp"
)

type TCPState string

const (
	TCPStateNone        TCPState = "NONE"
	TCPStateSynSent     TCPState = "SYN_SENT"
	TCPStateSynRecv     TCPState = "SYN_RECV"
	TCPStateEstablished TCPState = "ESTABLISHED"
	TCPStateFinWait     TCPState = "FIN_WAIT"
	TCPStateCloseWait   TCPState = "CLOSE_WAIT"
	TCPStateLastAck     TCPState = "LAST_ACK"
	TCPStateTimeWait    TCPState = "TIME_WAIT"
	TCPStateClose       TCPState = "CLOSE"
	TCPStateSynSent2    TCPState = "SYN_SENT2"
)

func Parse(contents []byte) Table {
	var table Table
	for line := range strings.Lines(string(contents)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if fields[0] != "ipv4" {
			table.Skipped++
			continue
		}
		if len(fields) < 4 {
			table.Malformed++
			continue
		}

		protocol := Protocol(fields[2])
		protocolNumber, supported := protocolNumbers[protocol]
		if !supported {
			table.Skipped++
			continue
		}
		if fields[1] != "2" || fields[3] != protocolNumber {
			table.Malformed++
			continue
		}

		entry, ok := parseEntry(protocol, fields[4:])
		if !ok {
			table.Malformed++
			continue
		}
		table.Entries = append(table.Entries, entry)
	}
	return table
}

var protocolNumbers = map[Protocol]string{
	ProtocolTCP:  "6",
	ProtocolUDP:  "17",
	ProtocolICMP: "1",
}

var tcpStates = []TCPState{
	TCPStateNone,
	TCPStateSynSent,
	TCPStateSynRecv,
	TCPStateEstablished,
	TCPStateFinWait,
	TCPStateCloseWait,
	TCPStateLastAck,
	TCPStateTimeWait,
	TCPStateClose,
	TCPStateSynSent2,
}

var tupleKeysAfterSource = []string{"dst", "sport", "dport", "type", "code", "id", "bytes"}

func parseEntry(protocol Protocol, fields []string) (Entry, bool) {
	entry := Entry{Protocol: protocol}
	var tupleValues []map[string]string

	for _, field := range fields {
		key, value, isKeyValue := strings.Cut(field, "=")
		switch {
		case field == "[UNREPLIED]":
			entry.Unreplied = true
		case field == "[ASSURED]":
			entry.Assured = true
		case strings.HasPrefix(field, "["):
		case !isKeyValue:
			if len(tupleValues) > 0 {
				return Entry{}, false
			}
			if _, err := strconv.ParseUint(field, 10, 64); err == nil {
				continue
			}
			if protocol != ProtocolTCP || entry.TCPState != "" || !slices.Contains(tcpStates, TCPState(field)) {
				return Entry{}, false
			}
			entry.TCPState = TCPState(field)
		case key == "src":
			if len(tupleValues) == 2 {
				return Entry{}, false
			}
			tupleValues = append(tupleValues, map[string]string{"src": value})
		case slices.Contains(tupleKeysAfterSource, key):
			if len(tupleValues) == 0 {
				return Entry{}, false
			}
			currentTupleValues := tupleValues[len(tupleValues)-1]
			if _, alreadySet := currentTupleValues[key]; alreadySet {
				return Entry{}, false
			}
			currentTupleValues[key] = value
		}
	}
	if len(tupleValues) != 2 {
		return Entry{}, false
	}

	var originalOK, replyOK bool
	entry.Original, originalOK = parseTuple(protocol, tupleValues[0])
	entry.Reply, replyOK = parseTuple(protocol, tupleValues[1])
	if !originalOK || !replyOK {
		return Entry{}, false
	}

	originalBytesText, originalCounted := tupleValues[0]["bytes"]
	replyBytesText, replyCounted := tupleValues[1]["bytes"]
	if originalCounted != replyCounted {
		return Entry{}, false
	}
	if originalCounted {
		originalBytes, originalErr := strconv.ParseUint(originalBytesText, 10, 64)
		replyBytes, replyErr := strconv.ParseUint(replyBytesText, 10, 64)
		if originalErr != nil || replyErr != nil {
			return Entry{}, false
		}
		entry.Bytes = &ByteCounts{Original: originalBytes, Reply: replyBytes}
	}

	return entry, true
}

func parseTuple(protocol Protocol, tupleValues map[string]string) (Tuple, bool) {
	source, sourceErr := netip.ParseAddr(tupleValues["src"])
	destination, destinationErr := netip.ParseAddr(tupleValues["dst"])
	if sourceErr != nil || destinationErr != nil || !source.Is4() || !destination.Is4() {
		return Tuple{}, false
	}

	if protocol == ProtocolICMP {
		icmpType, typeErr := strconv.ParseUint(tupleValues["type"], 10, 8)
		icmpCode, codeErr := strconv.ParseUint(tupleValues["code"], 10, 8)
		icmpID, idErr := strconv.ParseUint(tupleValues["id"], 10, 16)
		if typeErr != nil || codeErr != nil || idErr != nil {
			return Tuple{}, false
		}
		return Tuple{
			Source:      netip.AddrPortFrom(source, 0),
			Destination: netip.AddrPortFrom(destination, 0),
			ICMP:        ICMP{Type: uint8(icmpType), Code: uint8(icmpCode), ID: uint16(icmpID)},
		}, true
	}

	sourcePort, sourcePortErr := strconv.ParseUint(tupleValues["sport"], 10, 16)
	destinationPort, destinationPortErr := strconv.ParseUint(tupleValues["dport"], 10, 16)
	if sourcePortErr != nil || destinationPortErr != nil {
		return Tuple{}, false
	}
	return Tuple{
		Source:      netip.AddrPortFrom(source, uint16(sourcePort)),
		Destination: netip.AddrPortFrom(destination, uint16(destinationPort)),
	}, true
}
