package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"runtime/debug"

	"github.com/desruc/wayout/internal/config"
)

func main() {
	os.Exit(run(os.Args[1:], os.Environ(), moduleVersion(), os.Stdout, os.Stderr))
}

func run(args, environ []string, version string, stdout, stderr io.Writer) int {
	flagSet := flag.NewFlagSet("wayout", flag.ContinueOnError)
	flagSet.SetOutput(stderr)
	showVersion := flagSet.Bool("version", false, "print the version and exit")

	if err := flagSet.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	if flagSet.NArg() > 0 {
		if _, err := fmt.Fprintf(stderr, "unexpected argument %q\n", flagSet.Arg(0)); err != nil {
			return 1
		}
		flagSet.Usage()
		return 2
	}

	if *showVersion {
		if _, err := fmt.Fprintf(stdout, "wayout %s\n", version); err != nil {
			return 1
		}
		return 0
	}

	if _, err := config.Load(environ); err != nil {
		if _, err := fmt.Fprintf(stderr, "invalid configuration:\n%v\n", err); err != nil {
			return 1
		}
		return 2
	}

	flagSet.Usage()
	return 2
}

func moduleVersion() string {
	buildInfo, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	return buildInfo.Main.Version
}
