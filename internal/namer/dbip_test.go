package namer

import (
	"bytes"
	"compress/gzip"
	"errors"
	"io/fs"
	"net/netip"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

const fixturePath = "../../testdata/dbip-asn-lite.csv"

func TestDBIPNamesTheOwnersOfPublicIPv4Addresses(t *testing.T) {
	fixture, err := os.Open(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = fixture.Close() }()
	database, err := ReadDBIP(fixture)
	if err != nil {
		t.Fatalf("ReadDBIP: %v", err)
	}

	tests := []struct {
		address   string
		wantOwner NetworkOwner
		wantFound bool
	}{
		{"192.0.2.0", NetworkOwner{ASNumber: 64497, Name: "owner-2"}, true},
		{"192.0.2.127", NetworkOwner{ASNumber: 64497, Name: "owner-2"}, true},
		{"192.0.2.128", NetworkOwner{}, false},
		{"192.0.2.192", NetworkOwner{ASNumber: 64498, Name: "owner-3"}, true},
		{"198.51.100.7", NetworkOwner{ASNumber: 64497, Name: "owner-2"}, true},
		{"::ffff:192.0.2.1", NetworkOwner{ASNumber: 64497, Name: "owner-2"}, true},
		{"203.0.113.1", NetworkOwner{}, false},
		{"255.255.255.254", NetworkOwner{}, false},
		{"10.1.2.3", NetworkOwner{}, false},
		{"2001:db8::1", NetworkOwner{}, false},
	}
	for _, test := range tests {
		owner, found := database.NetworkOwner(netip.MustParseAddr(test.address))
		if owner != test.wantOwner || found != test.wantFound {
			t.Errorf("NetworkOwner(%s) = %+v, %v, want %+v, %v", test.address, owner, found, test.wantOwner, test.wantFound)
		}
	}
	if got := database.RangeCount(); got != 4 {
		t.Errorf("RangeCount() = %d, want the fixture's 4 IPv4 ranges, without its IPv6 one", got)
	}
}

func TestReadDBIPRefusesAFileItCantTrust(t *testing.T) {
	tests := []struct {
		name     string
		contents string
	}{
		{"empty", ""},
		{"only IPv6", "2001:db8::,2001:db8::ffff,64496,owner-1\n"},
		{"missing a column", "192.0.2.0,192.0.2.255,64496\n"},
		{"not an address", "192.0.2.0,192.0.2.x,64496,owner-1\n"},
		{"not an AS number", "192.0.2.0,192.0.2.255,AS64496,owner-1\n"},
		{"no owner name", "192.0.2.0,192.0.2.255,64496,\n"},
		{"backwards", "192.0.2.255,192.0.2.0,64496,owner-1\n"},
		{"mixed families", "192.0.2.0,2001:db8::,64496,owner-1\n"},
		{"overlapping", "192.0.2.0,192.0.2.200,64496,owner-1\n192.0.2.100,192.0.2.255,64497,owner-2\n"},
		{"out of order", "198.51.100.0,198.51.100.255,64496,owner-1\n192.0.2.0,192.0.2.255,64497,owner-2\n"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if _, err := ReadDBIP(strings.NewReader(test.contents)); err == nil {
				t.Errorf("ReadDBIP(%q) succeeded, want an error so the build fails instead of shipping it", test.contents)
			}
		})
	}
}

func TestOpenDBIPReadsTheCompressedFileAndRefusesATruncatedOne(t *testing.T) {
	fixture, err := os.ReadFile(fixturePath)
	if err != nil {
		t.Fatal(err)
	}
	var compressed bytes.Buffer
	compressor := gzip.NewWriter(&compressed)
	if _, err := compressor.Write(fixture); err != nil {
		t.Fatal(err)
	}
	if err := compressor.Close(); err != nil {
		t.Fatal(err)
	}
	folder := t.TempDir()
	completePath := filepath.Join(folder, "complete.csv.gz")
	truncatedPath := filepath.Join(folder, "truncated.csv.gz")
	if err := os.WriteFile(completePath, compressed.Bytes(), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(truncatedPath, compressed.Bytes()[:compressed.Len()-4], 0o600); err != nil {
		t.Fatal(err)
	}

	database, err := OpenDBIP(completePath)
	if err != nil {
		t.Fatalf("OpenDBIP: %v", err)
	}
	if owner, _ := database.NetworkOwner(netip.MustParseAddr("192.0.2.1")); owner.Name != "owner-2" {
		t.Errorf("owner of 192.0.2.1 = %+v, want owner-2", owner)
	}
	if _, err := OpenDBIP(truncatedPath); err == nil {
		t.Error("OpenDBIP of a truncated file succeeded, want an error")
	}
	if _, err := OpenDBIP(filepath.Join(folder, "missing.csv.gz")); !errors.Is(err, fs.ErrNotExist) {
		t.Errorf("OpenDBIP of a missing file = %v, want an error that is fs.ErrNotExist, so Wayout can run without it", err)
	}
}

func TestTheImageInstallsTheDatabaseWhereWayoutReadsIt(t *testing.T) {
	dockerfile, err := os.ReadFile("../../Dockerfile")
	if err != nil {
		t.Fatal(err)
	}
	if !regexp.MustCompile(`(?m)^COPY .* ` + regexp.QuoteMeta(DBIPPath) + `$`).Match(dockerfile) {
		t.Errorf("the Dockerfile doesn't copy the DB-IP database to %s, where Wayout reads it, so the image would show no network owners", DBIPPath)
	}
}
