package main

import (
	"fmt"
	"os"

	"github.com/desruc/wayout/internal/namer"
)

const minimumRangeCount = 100_000

func main() {
	if len(os.Args) != 2 {
		fmt.Fprintln(os.Stderr, "usage: check-dbip <dbip-asn-lite.csv.gz>")
		os.Exit(2)
	}
	database, err := namer.OpenDBIP(os.Args[1])
	if err != nil {
		fmt.Fprintf(os.Stderr, "can't use the DB-IP database: %v\n", err)
		os.Exit(1)
	}
	if database.RangeCount() < minimumRangeCount {
		fmt.Fprintf(os.Stderr, "the DB-IP database has %d IPv4 ranges, want at least %d, so it's probably cut short\n", database.RangeCount(), minimumRangeCount)
		os.Exit(1)
	}
	fmt.Printf("the DB-IP database has %d IPv4 ranges\n", database.RangeCount())
}
