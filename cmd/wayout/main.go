package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"runtime/debug"
	"strings"

	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/logging"
	"github.com/desruc/wayout/internal/snapshot"
)

var stampedVersion string

func main() {
	version := stampedVersion
	if version == "" {
		version = moduleVersion()
	}
	os.Exit(run(os.Args[1:], os.Environ(), version, os.Stdout, os.Stderr))
}

func run(args, environ []string, version string, stdout, stderr io.Writer) int {
	flagSet := flag.NewFlagSet("wayout", flag.ContinueOnError)
	flagSet.SetOutput(stderr)
	flagSet.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: wayout [--version]\n       wayout snapshot [--raw] <folder>\n       wayout sanitise <raw-folder> <folder>")
		flagSet.PrintDefaults()
	}
	showVersion := flagSet.Bool("version", false, "print the version and exit")

	if err := flagSet.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}

	switch flagSet.Arg(0) {
	case "snapshot":
		return runSnapshot(flagSet.Args()[1:], environ, stderr)
	case "sanitise":
		return runSanitise(flagSet.Args()[1:], environ, stderr)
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

	loadedConfig, err := config.Load(environ)
	if err != nil {
		if _, err := fmt.Fprintf(stderr, "invalid configuration:\n%v\n", err); err != nil {
			return 1
		}
		return 2
	}

	logger := logging.New(stderr, loadedConfig.LogLevel)
	logOutwardFeatures(logger, loadedConfig)

	flagSet.Usage()
	return 2
}

func runSnapshot(args, environ []string, stderr io.Writer) int {
	flagSet := flag.NewFlagSet("wayout snapshot", flag.ContinueOnError)
	flagSet.SetOutput(stderr)
	flagSet.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: wayout snapshot [--raw] <folder>")
		flagSet.PrintDefaults()
	}
	writeRaw := flagSet.Bool("raw", false, "write the files unsanitised, with this server's real IP addresses and container names")

	if err := flagSet.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flagSet.NArg() != 1 {
		if _, err := fmt.Fprintln(stderr, "want exactly one folder to write the snapshot to"); err != nil {
			return 1
		}
		flagSet.Usage()
		return 2
	}

	loadedConfig, err := config.Load(environ)
	if err != nil {
		if _, err := fmt.Fprintf(stderr, "invalid configuration:\n%v\n", err); err != nil {
			return 1
		}
		return 2
	}

	logger := logging.New(stderr, loadedConfig.LogLevel)
	dockerClient := docker.NewClient(loadedConfig.Docker)
	captureSnapshot := snapshot.Capture
	if *writeRaw {
		captureSnapshot = snapshot.CaptureRaw
	}
	if err := captureSnapshot(context.Background(), dockerClient, loadedConfig.ProcRoot, flagSet.Arg(0), logger); err != nil {
		logger.Error("snapshot failed", "error", err)
		return 1
	}
	return 0
}

func runSanitise(args, environ []string, stderr io.Writer) int {
	flagSet := flag.NewFlagSet("wayout sanitise", flag.ContinueOnError)
	flagSet.SetOutput(stderr)
	flagSet.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: wayout sanitise <raw-folder> <folder>")
		flagSet.PrintDefaults()
	}

	if err := flagSet.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flagSet.NArg() != 2 {
		if _, err := fmt.Fprintln(stderr, "want the raw snapshot's folder and a folder to write the sanitised snapshot to"); err != nil {
			return 1
		}
		flagSet.Usage()
		return 2
	}

	loadedConfig, err := config.Load(environ)
	if err != nil {
		if _, err := fmt.Fprintf(stderr, "invalid configuration:\n%v\n", err); err != nil {
			return 1
		}
		return 2
	}

	logger := logging.New(stderr, loadedConfig.LogLevel)
	if err := snapshot.SanitiseFolder(flagSet.Arg(0), flagSet.Arg(1), logger); err != nil {
		logger.Error("sanitise failed", "error", err)
		return 1
	}
	return 0
}

func logOutwardFeatures(logger *slog.Logger, loadedConfig config.Config) {
	logger.Info("outward-touching features",
		"proxy_probe", loadedConfig.ProxyProbe,
		"exit_ip_check", loadedConfig.ExitIPCheck,
		"ip_providers_direct", providerListText(loadedConfig.IPProvidersDirect),
		"ip_providers_tunnel", providerListText(loadedConfig.IPProvidersTunnel),
	)
}

func providerListText(providerURLs []*url.URL) string {
	if len(providerURLs) == 0 {
		return "default"
	}
	providerTexts := make([]string, len(providerURLs))
	for index, providerURL := range providerURLs {
		providerTexts[index] = providerURL.Redacted()
	}
	return strings.Join(providerTexts, ",")
}

func moduleVersion() string {
	buildInfo, ok := debug.ReadBuildInfo()
	if !ok {
		return "unknown"
	}
	return buildInfo.Main.Version
}
