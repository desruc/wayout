package main

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/desruc/wayout/internal/snapshot/snapshottest"
	"github.com/desruc/wayout/internal/store"
)

const fixtureFolder = "../../testdata/snapshots/server-1"

func TestRunPrintsVersion(t *testing.T) {
	var stdout, stderr bytes.Buffer

	exitCode := run([]string{"--version"}, nil, "v1.2.3", &stdout, &stderr)

	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", exitCode, stderr.String())
	}
	if got, want := stdout.String(), "wayout v1.2.3\n"; got != want {
		t.Errorf("stdout = %q, want %q", got, want)
	}
}

func TestRunWithoutArgumentsPrintsUsage(t *testing.T) {
	var stdout, stderr bytes.Buffer

	exitCode := run(nil, nil, "v1.2.3", &stdout, &stderr)

	if exitCode != 2 {
		t.Errorf("exit code = %d, want 2", exitCode)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("-version")) {
		t.Errorf("stderr does not list the version flag: %q", stderr.String())
	}
}

func TestRunRejectsUnexpectedArgument(t *testing.T) {
	var stdout, stderr bytes.Buffer

	exitCode := run([]string{"--version", "extra"}, nil, "v1.2.3", &stdout, &stderr)

	if exitCode != 2 {
		t.Errorf("exit code = %d, want 2", exitCode)
	}
	if stdout.Len() != 0 {
		t.Errorf("stdout = %q, want nothing", stdout.String())
	}
	if !bytes.Contains(stderr.Bytes(), []byte(`unexpected argument "extra"`)) {
		t.Errorf("stderr does not name the argument: %q", stderr.String())
	}
}

func TestRunRejectsInvalidConfiguration(t *testing.T) {
	var stdout, stderr bytes.Buffer

	exitCode := run([]string{"run"}, []string{"WAYOUT_RETENTON=7d"}, "v1.2.3", &stdout, &stderr)

	if exitCode != 2 {
		t.Errorf("exit code = %d, want 2", exitCode)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("unknown variable WAYOUT_RETENTON")) {
		t.Errorf("stderr does not name the variable: %q", stderr.String())
	}
}

func TestRunLogsOutwardFeaturesBeforeStarting(t *testing.T) {
	var stdout, stderr bytes.Buffer
	environ := []string{
		"WAYOUT_DATA_DIR=" + t.TempDir(),
		"WAYOUT_PROC_ROOT=" + t.TempDir(),
		"WAYOUT_PROXY_PROBE=false",
		"WAYOUT_IP_PROVIDERS_TUNNEL=https://user:secret@ip.example.com/,http://192.0.2.10/ip",
	}

	exitCode := run([]string{"run"}, environ, "v1.2.3", &stdout, &stderr)

	if exitCode != 1 {
		t.Errorf("exit code = %d, want 1 for a proc root without the host's connection table", exitCode)
	}
	for _, want := range []string{
		`level=INFO msg="outward-touching features" proxy_probe=false exit_ip_check=true ip_providers_direct=https://am.i.mullvad.net/ip,https://v4.ident.me/,https://ipv4.seeip.org/ ip_providers_tunnel=https://user:xxxxx@ip.example.com/,http://<redacted>/ip`,
		"can't read the host's connection table",
	} {
		if !bytes.Contains(stderr.Bytes(), []byte(want)) {
			t.Errorf("stderr = %q, want it to contain %q", stderr.String(), want)
		}
	}
}

func TestRunServesHealthUntilTerminated(t *testing.T) {
	var stdout, stderr bytes.Buffer
	listenAddress := freeAddress(t)
	environ := []string{
		"WAYOUT_LISTEN=" + listenAddress,
		"WAYOUT_DATA_DIR=" + t.TempDir(),
		"WAYOUT_PROC_ROOT=" + filepath.Join(fixtureFolder, "proc"),
		"DOCKER_HOST=tcp://" + snapshottest.ServeDocker(t, fixtureFolder).Address,
		"WAYOUT_PROXY_PROBE=false",
		"WAYOUT_EXIT_IP_CHECK=false",
	}
	exited := make(chan int, 1)
	go func() { exited <- run([]string{"run"}, environ, "v1.2.3", &stdout, &stderr) }()

	waitForHealth(t, "http://"+listenAddress+"/healthz", exited)
	if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}

	if exitCode := <-exited; exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", exitCode, stderr.String())
	}
	if !bytes.Contains(stderr.Bytes(), []byte("serving the page and API")) {
		t.Errorf("stderr = %q, want it to say it served", stderr.String())
	}
}

func TestRunStopsServingWhenCollectingFails(t *testing.T) {
	var stdout, stderr bytes.Buffer
	dataDir := t.TempDir()
	database, err := store.Open(t.Context(), dataDir, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	rawDatabase, err := sql.Open("sqlite", filepath.Join(dataDir, "wayout.db"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDatabase.Exec("DROP TABLE exit_ip_checks"); err != nil {
		t.Fatal(err)
	}
	if err := rawDatabase.Close(); err != nil {
		t.Fatal(err)
	}
	environ := []string{
		"WAYOUT_LISTEN=" + freeAddress(t),
		"WAYOUT_DATA_DIR=" + dataDir,
		"WAYOUT_PROC_ROOT=" + filepath.Join(fixtureFolder, "proc"),
		"DOCKER_HOST=tcp://" + snapshottest.ServeDocker(t, fixtureFolder).Address,
		"WAYOUT_PROXY_PROBE=false",
		"WAYOUT_EXIT_IP_CHECK=false",
	}
	exited := make(chan int, 1)
	go func() { exited <- run([]string{"run"}, environ, "v1.2.3", &stdout, &stderr) }()

	select {
	case exitCode := <-exited:
		if exitCode != 1 || !bytes.Contains(stderr.Bytes(), []byte("collecting failed")) {
			t.Errorf("exit code = %d, want 1 after collecting failed; stderr: %s", exitCode, stderr.String())
		}
	case <-time.After(10 * time.Second):
		t.Fatal("wayout run kept serving after collecting failed")
	}
}

func TestStopWhileReadingTheFirstContainersEndsRunCleanlyAndDumpWithAnError(t *testing.T) {
	for _, testCase := range []struct {
		command      string
		wantExitCode int
	}{{"run", 0}, {"dump", 1}} {
		t.Run(testCase.command, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			silentDocker, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = silentDocker.Close() })
			environ := []string{
				"WAYOUT_LISTEN=" + freeAddress(t),
				"WAYOUT_DATA_DIR=" + t.TempDir(),
				"WAYOUT_PROC_ROOT=" + filepath.Join(fixtureFolder, "proc"),
				"DOCKER_HOST=tcp://" + silentDocker.Addr().String(),
				"WAYOUT_PROXY_PROBE=false",
				"WAYOUT_EXIT_IP_CHECK=false",
			}
			exited := make(chan int, 1)
			go func() { exited <- run([]string{testCase.command}, environ, "v1.2.3", &stdout, &stderr) }()

			dockerConnection, err := silentDocker.Accept()
			if err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() { _ = dockerConnection.Close() })
			if err := syscall.Kill(os.Getpid(), syscall.SIGTERM); err != nil {
				t.Fatal(err)
			}

			if exitCode := <-exited; exitCode != testCase.wantExitCode {
				t.Errorf("exit code = %d, want %d; stderr: %s", exitCode, testCase.wantExitCode, stderr.String())
			}
		})
	}
}

func TestRunAndDumpRefuseWithoutPIDHostBeforeOpeningTheDatabase(t *testing.T) {
	hostOnlyProcRoot := t.TempDir()
	if err := os.CopyFS(filepath.Join(hostOnlyProcRoot, "1"), os.DirFS(filepath.Join(fixtureFolder, "proc", "1"))); err != nil {
		t.Fatal(err)
	}
	dockerEndpoint := snapshottest.ServeDocker(t, fixtureFolder)

	for _, command := range []string{"run", "dump"} {
		t.Run(command, func(t *testing.T) {
			var stdout, stderr bytes.Buffer
			dataDir := t.TempDir()
			environ := []string{
				"WAYOUT_LISTEN=" + freeAddress(t),
				"WAYOUT_DATA_DIR=" + dataDir,
				"WAYOUT_PROC_ROOT=" + hostOnlyProcRoot,
				"DOCKER_HOST=tcp://" + dockerEndpoint.Address,
				"WAYOUT_PROXY_PROBE=false",
				"WAYOUT_EXIT_IP_CHECK=false",
			}

			exitCode := run([]string{command}, environ, "v1.2.3", &stdout, &stderr)

			if exitCode != 1 || !bytes.Contains(stderr.Bytes(), []byte("run Wayout with --pid=host")) {
				t.Errorf("exit code = %d, want 1 with an error naming --pid=host; stderr: %s", exitCode, stderr.String())
			}
			if bytes.Contains(stderr.Bytes(), []byte("stopped while Wayout read it")) {
				t.Errorf("stderr = %s, want no warning that a container stopped", stderr.String())
			}
			dataFiles, err := os.ReadDir(dataDir)
			if err != nil {
				t.Fatal(err)
			}
			if len(dataFiles) != 0 {
				t.Errorf("data folder has %v, want it left empty", dataFiles)
			}
		})
	}
}

func TestRunStopsWhenItCantListen(t *testing.T) {
	var stdout, stderr bytes.Buffer
	takenListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = takenListener.Close() })
	environ := []string{
		"WAYOUT_LISTEN=" + takenListener.Addr().String(),
		"WAYOUT_DATA_DIR=" + t.TempDir(),
		"WAYOUT_PROC_ROOT=" + filepath.Join(fixtureFolder, "proc"),
		"DOCKER_HOST=tcp://" + snapshottest.ServeDocker(t, fixtureFolder).Address,
		"WAYOUT_PROXY_PROBE=false",
		"WAYOUT_EXIT_IP_CHECK=false",
	}

	exitCode := run([]string{"run"}, environ, "v1.2.3", &stdout, &stderr)

	if exitCode != 1 {
		t.Errorf("exit code = %d, want 1", exitCode)
	}
	if !bytes.Contains(stderr.Bytes(), []byte("set WAYOUT_LISTEN to a free port")) {
		t.Errorf("stderr = %q, want it to say to set WAYOUT_LISTEN", stderr.String())
	}
	if bytes.Contains(stderr.Bytes(), []byte("started collecting")) {
		t.Errorf("stderr = %q, want it to stop before collecting", stderr.String())
	}
}

func TestDumpPrintsTheFixtureAsJSON(t *testing.T) {
	var stdout, stderr bytes.Buffer
	dockerEndpoint := snapshottest.ServeDocker(t, fixtureFolder)
	dataDir := t.TempDir()
	database, err := store.Open(t.Context(), dataDir, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	if err := database.Close(); err != nil {
		t.Fatal(err)
	}
	environ := []string{
		"WAYOUT_DATA_DIR=" + dataDir,
		"WAYOUT_PROC_ROOT=" + filepath.Join(fixtureFolder, "proc"),
		"DOCKER_HOST=tcp://" + dockerEndpoint.Address,
		"WAYOUT_PROXY_PROBE=false",
		"WAYOUT_EXIT_IP_CHECK=false",
	}

	exitCode := run([]string{"dump"}, environ, "v1.2.3", &stdout, &stderr)

	if exitCode != 0 {
		t.Fatalf("exit code = %d, want 0; stderr: %s", exitCode, stderr.String())
	}
	var printed struct {
		Containers []struct {
			Name  string
			VPN   bool
			Route struct {
				Kind  string
				Proxy struct {
					Container string
					Verdict   string
				}
			}
		}
		Destinations []struct{ Connections int }
	}
	if err := json.Unmarshal(stdout.Bytes(), &printed); err != nil {
		t.Fatalf("stdout isn't JSON: %v\n%s", err, stdout.String())
	}
	routeKinds := map[string]string{}
	for _, container := range printed.Containers {
		routeKinds[container.Name] = container.Route.Kind
		if container.Route.Kind == "possible_proxy" && (container.Route.Proxy.Container != "vpn-1" || container.Route.Proxy.Verdict != "not_verified") {
			t.Errorf("%s's proxy = %+v, want vpn-1, not verified", container.Name, container.Route.Proxy)
		}
		if container.VPN != (container.Name == "vpn-1") {
			t.Errorf("%s vpn = %v, want only vpn-1 to be a VPN container", container.Name, container.VPN)
		}
	}
	for containerName, wantKind := range map[string]string{"vpn-1": "vpn", "app-6": "possible_proxy", "app-7": "direct"} {
		if routeKinds[containerName] != wantKind {
			t.Errorf("%s route = %q, want %q", containerName, routeKinds[containerName], wantKind)
		}
	}
	if len(printed.Destinations) == 0 {
		t.Error("no destinations printed, want the fixture's")
	}
}

func TestRunSnapshotAndSanitiseRejectInvalidArguments(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantStderr string
	}{
		{"snapshot without a folder", []string{"snapshot"}, "want exactly one folder"},
		{"raw snapshot without a folder", []string{"snapshot", "--raw"}, "want exactly one folder"},
		{"sanitise without the output folder", []string{"sanitise", "raw"}, "want the raw snapshot's folder and a folder"},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			var stdout, stderr bytes.Buffer

			exitCode := run(test.args, nil, "v1.2.3", &stdout, &stderr)

			if exitCode != 2 {
				t.Errorf("exit code = %d, want 2", exitCode)
			}
			if !bytes.Contains(stderr.Bytes(), []byte(test.wantStderr)) {
				t.Errorf("stderr = %q, want it to contain %q", stderr.String(), test.wantStderr)
			}
		})
	}
}

func freeAddress(t *testing.T) string {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	address := listener.Addr().String()
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return address
}

func waitForHealth(t *testing.T, healthURL string, exited <-chan int) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		select {
		case exitCode := <-exited:
			t.Fatalf("wayout run exited with %d before serving", exitCode)
		default:
		}
		response, err := http.Get(healthURL)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				return
			}
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("%s didn't answer within 10 seconds", healthURL)
}
