package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"runtime/debug"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/desruc/wayout/internal/api"
	"github.com/desruc/wayout/internal/collector"
	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/docker"
	"github.com/desruc/wayout/internal/logging"
	"github.com/desruc/wayout/internal/namer"
	"github.com/desruc/wayout/internal/snapshot"
	"github.com/desruc/wayout/internal/store"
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
		_, _ = fmt.Fprintln(stderr, "usage: wayout [--version]\n       wayout run\n       wayout dump\n       wayout snapshot [--raw] <folder>\n       wayout sanitise <raw-folder> <folder>")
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
	case "run":
		return runCollector(flagSet.Args()[1:], environ, stderr)
	case "dump":
		return runDump(flagSet.Args()[1:], environ, stdout, stderr)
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

	flagSet.Usage()
	return 2
}

func runCollector(args, environ []string, stderr io.Writer) int {
	return withCollector("run", store.Open, args, environ, stderr, func(ctx context.Context, loadedConfig config.Config, runningCollector *collector.Collector, database *store.Store, logger *slog.Logger) int {
		readingDatabase, err := store.OpenReadOnly(ctx, loadedConfig.DataDir)
		if err != nil {
			logger.Error("couldn't open the database for the API", "error", err)
			return 1
		}
		defer func() {
			if err := readingDatabase.Close(); err != nil {
				logger.Error("couldn't close the database for the API", "error", err)
			}
		}()
		networkOwners, err := loadNetworkOwners(logger)
		if err != nil {
			logger.Error("couldn't read the network-owner database", "error", err)
			return 1
		}
		server, err := api.Listen(loadedConfig, readingDatabase, networkOwners, logger)
		if err != nil {
			logger.Error("couldn't start", "error", err)
			return 1
		}

		runContext, stopRunning := context.WithCancel(ctx)
		defer stopRunning()
		var collectErr, serveErr error
		var workers sync.WaitGroup
		workers.Go(func() {
			defer stopRunning()
			collectErr = runningCollector.Run(runContext, database)
		})
		workers.Go(func() {
			defer stopRunning()
			serveErr = server.Serve(runContext)
		})
		workers.Wait()

		exitCode := 0
		if collectErr != nil {
			logger.Error("collecting failed", "error", collectErr)
			exitCode = 1
		}
		if serveErr != nil {
			logger.Error("serving failed", "error", serveErr)
			exitCode = 1
		}
		return exitCode
	})
}

func loadNetworkOwners(logger *slog.Logger) (namer.Namer, error) {
	loadStartedAt := time.Now()
	database, err := namer.OpenDBIP(namer.DBIPPath)
	if errors.Is(err, fs.ErrNotExist) {
		logger.Info("no network-owner database, so destinations show without the network that owns them; the Docker image has one", "path", namer.DBIPPath)
		return namer.Unnamed{}, nil
	}
	if err != nil {
		return nil, err
	}
	// Reading the file allocates several times what the database keeps, and
	// Go would otherwise hold on to that memory for a while after it's freed.
	debug.FreeOSMemory()
	logger.Info("naming network owners from DB-IP's IP to ASN Lite", "ranges", database.RangeCount(), "took", time.Since(loadStartedAt).Round(time.Millisecond))
	return database, nil
}

func runDump(args, environ []string, stdout, stderr io.Writer) int {
	return withCollector("dump", openReadOnlyStore, args, environ, stderr, func(ctx context.Context, _ config.Config, lookingCollector *collector.Collector, database *store.Store, logger *slog.Logger) int {
		picture, err := lookingCollector.Look(ctx, database)
		if err != nil {
			logger.Error("couldn't read the current picture", "error", err)
			return 1
		}
		encoder := json.NewEncoder(stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(newDump(picture)); err != nil {
			logger.Error("couldn't write the current picture", "error", err)
			return 1
		}
		return 0
	})
}

func openReadOnlyStore(ctx context.Context, dataDir string, _ *slog.Logger) (*store.Store, error) {
	return store.OpenReadOnly(ctx, dataDir)
}

func withCollector(command string, openStore func(context.Context, string, *slog.Logger) (*store.Store, error), args, environ []string, stderr io.Writer, use func(context.Context, config.Config, *collector.Collector, *store.Store, *slog.Logger) int) int {
	flagSet := flag.NewFlagSet("wayout "+command, flag.ContinueOnError)
	flagSet.SetOutput(stderr)
	flagSet.Usage = func() {
		_, _ = fmt.Fprintln(stderr, "usage: wayout "+command)
	}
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

	loadedConfig, err := config.Load(environ)
	if err != nil {
		if _, err := fmt.Fprintf(stderr, "invalid configuration:\n%v\n", err); err != nil {
			return 1
		}
		return 2
	}
	logger := logging.New(stderr, loadedConfig.LogLevel)
	logOutwardFeatures(logger, loadedConfig)

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	newCollector, err := collector.New(ctx, loadedConfig, logger)
	if err != nil {
		if command == "run" && ctx.Err() != nil {
			return 0
		}
		logger.Error("couldn't start", "error", err)
		return 1
	}

	database, err := openStore(ctx, loadedConfig.DataDir, logger)
	if err != nil {
		if command == "run" && ctx.Err() != nil {
			return 0
		}
		logger.Error("couldn't open the database", "error", err)
		return 1
	}
	defer func() {
		if err := database.Close(); err != nil {
			logger.Error("couldn't close the database", "error", err)
		}
	}()
	return use(ctx, loadedConfig, newCollector, database, logger)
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
