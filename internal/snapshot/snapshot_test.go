package snapshot

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/docker"
)

const testProcRoot = "testdata/proc"

const (
	vpn1ContainerID = "29965e2715a3d15f7b324dcc6810dbb7329a29efb9ab0c3a049f5dcbd60202e8"
	app1ContainerID = "75e2f9bca6a97403fcd7acd33f27a7365c0390c2311d06cd16c1fff29b0ff071"
	app2ContainerID = "c581492dd73a209465fe52e7a539344c2fcf052478b9593261e15a5c740bbfed"
)

func TestCaptureWritesASanitisedSnapshotEveryoneCanRead(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "snapshot")

	if err := Capture(context.Background(), fakeDaemonClient(t), testProcRoot, folder, slog.New(slog.DiscardHandler)); err != nil {
		t.Fatalf("Capture: %v", err)
	}

	wantPaths := []string{
		"docker/containers.json",
		"docker/containers/" + fmt.Sprintf(containerIDFormat, 1) + ".json",
		"docker/containers/" + fmt.Sprintf(containerIDFormat, 2) + ".json",
		"docker/containers/" + fmt.Sprintf(containerIDFormat, 3) + ".json",
		"docker/networks.json",
		"proc/1/net/dev",
		"proc/1/net/nf_conntrack",
		"proc/1190/net/dev",
		"proc/1190/net/nf_conntrack",
	}
	if paths := snapshotPaths(t, folder); !reflect.DeepEqual(paths, wantPaths) {
		t.Errorf("snapshot files =\n%v\nwant\n%v", paths, wantPaths)
	}

	assertModes(t, folder, 0o755, 0o644)

	written, err := load(folder)
	if err != nil {
		t.Fatalf("load: %v", err)
	}
	var names, networkModes []string
	for _, container := range written.containers {
		names = append(names, container.Name)
		networkModes = append(networkModes, container.NetworkMode)
	}
	if wantNames := []string{"vpn-1", "app-1", "app-2"}; !reflect.DeepEqual(names, wantNames) {
		t.Errorf("container names = %v, want %v", names, wantNames)
	}
	if wantNetworkModes := []string{"network-1", "container:" + fmt.Sprintf(containerIDFormat, 1), "bridge"}; !reflect.DeepEqual(networkModes, wantNetworkModes) {
		t.Errorf("network modes = %v, want %v", networkModes, wantNetworkModes)
	}
}

func TestSanitiseFolderWritesWhatCaptureWould(t *testing.T) {
	rawFolder := filepath.Join(t.TempDir(), "raw")
	sanitisedFolder := filepath.Join(t.TempDir(), "sanitised")
	capturedFolder := filepath.Join(t.TempDir(), "captured")
	logger := slog.New(slog.DiscardHandler)
	if err := CaptureRaw(context.Background(), fakeDaemonClient(t), testProcRoot, rawFolder, logger); err != nil {
		t.Fatalf("CaptureRaw: %v", err)
	}
	if err := Capture(context.Background(), fakeDaemonClient(t), testProcRoot, capturedFolder, logger); err != nil {
		t.Fatalf("Capture: %v", err)
	}

	if err := SanitiseFolder(rawFolder, sanitisedFolder, logger); err != nil {
		t.Fatalf("SanitiseFolder: %v", err)
	}

	capturedPaths := snapshotPaths(t, capturedFolder)
	if sanitisedPaths := snapshotPaths(t, sanitisedFolder); !reflect.DeepEqual(sanitisedPaths, capturedPaths) {
		t.Fatalf("sanitised files =\n%v\nwant\n%v", sanitisedPaths, capturedPaths)
	}
	for _, path := range capturedPaths {
		if sanitised, captured := readFile(t, filepath.Join(sanitisedFolder, path)), readFile(t, filepath.Join(capturedFolder, path)); !bytes.Equal(sanitised, captured) {
			t.Errorf("%s =\n%s\nwant\n%s", path, sanitised, captured)
		}
	}
}

func TestCaptureRaw(t *testing.T) {
	folder := filepath.Join(t.TempDir(), "snapshot")
	var logs bytes.Buffer

	err := CaptureRaw(context.Background(), fakeDaemonClient(t), testProcRoot, folder, slog.New(slog.NewTextHandler(&logs, nil)))
	if err != nil {
		t.Fatalf("CaptureRaw: %v", err)
	}

	wantPaths := []string{
		"docker/containers.json",
		"docker/containers/" + vpn1ContainerID + ".json",
		"docker/containers/" + app1ContainerID + ".json",
		"docker/containers/" + app2ContainerID + ".json",
		"docker/networks.json",
		"proc/1/net/dev",
		"proc/1/net/nf_conntrack",
		"proc/1190/net/dev",
		"proc/1190/net/nf_conntrack",
	}
	if paths := snapshotPaths(t, folder); !reflect.DeepEqual(paths, wantPaths) {
		t.Errorf("snapshot files =\n%v\nwant\n%v", paths, wantPaths)
	}
	assertModes(t, folder, 0o700, 0o600)

	for _, procPath := range []string{"1/net/dev", "1/net/nf_conntrack", "1190/net/dev", "1190/net/nf_conntrack"} {
		written := readFile(t, filepath.Join(folder, "proc", procPath))
		if source := readFile(t, filepath.Join(testProcRoot, procPath)); !bytes.Equal(written, source) {
			t.Errorf("proc/%s =\n%s\nwant the source file unchanged:\n%s", procPath, written, source)
		}
	}

	for _, path := range wantPaths {
		contents := readFile(t, filepath.Join(folder, path))
		for _, secret := range []string{"fake-secret", "user:secret", "API_KEY", "Labels", "Args", "no_proxy"} {
			if bytes.Contains(contents, []byte(secret)) {
				t.Errorf("%s contains %q:\n%s", path, secret, contents)
			}
		}
	}

	if !strings.Contains(logs.String(), `level=WARN msg="skipped the network files of a container that stopped during the snapshot" container=app-2 pid=9999`) {
		t.Errorf("logs do not report skipping app-2:\n%s", logs.String())
	}
}

func TestCaptureRawFailsWithoutHostNetworkFiles(t *testing.T) {
	folder := t.TempDir()

	err := CaptureRaw(context.Background(), fakeDaemonClient(t), t.TempDir(), folder, slog.New(slog.DiscardHandler))

	if !errors.Is(err, fs.ErrNotExist) || !strings.Contains(err.Error(), "host's network files at PID 1") {
		t.Errorf("CaptureRaw error = %v, want a missing file at PID 1", err)
	}
	if paths := snapshotPaths(t, folder); len(paths) > 0 {
		t.Errorf("snapshot files = %v, want none", paths)
	}
}

func TestCaptureRawRefusesFolderThatIsNotEmpty(t *testing.T) {
	folder := t.TempDir()
	if err := os.WriteFile(filepath.Join(folder, "notes.txt"), nil, 0o600); err != nil {
		t.Fatalf("WriteFile: %v", err)
	}

	err := CaptureRaw(context.Background(), fakeDaemonClient(t), testProcRoot, folder, slog.New(slog.DiscardHandler))

	if err == nil || !strings.Contains(err.Error(), "is not empty") {
		t.Errorf("CaptureRaw error = %v, want the folder refused as not empty", err)
	}
	if paths := snapshotPaths(t, folder); !reflect.DeepEqual(paths, []string{"notes.txt"}) {
		t.Errorf("folder files = %v, want only notes.txt", paths)
	}
}

func TestWriteRemovesPartialSnapshotWhenAWriteFails(t *testing.T) {
	folder := t.TempDir()
	files := map[string][]byte{
		"proc/1/net/dev": []byte("written before the failure"),
		"docker/containers/" + strings.Repeat("a", 300) + ".json": []byte("name too long to create"),
	}

	if err := writeFiles(files, folder, rawPermissions); err == nil {
		t.Fatal("write succeeded, want the over-long file name to fail")
	}
	if entries, err := os.ReadDir(folder); err != nil || len(entries) > 0 {
		t.Errorf("folder entries = %v (error %v), want the partial snapshot removed", entries, err)
	}
}

func fakeDaemonClient(t *testing.T) *docker.Client {
	responses := map[string]string{
		"GET /v1.44/containers/json": `[
			{"Id": "` + vpn1ContainerID + `", "Names": ["/vpn-1"], "Labels": {"password": "fake-secret"}},
			{"Id": "` + app1ContainerID + `", "Names": ["/app-1"]},
			{"Id": "` + app2ContainerID + `", "Names": ["/app-2"]}
		]`,
		"GET /v1.44/containers/" + vpn1ContainerID + "/json": `{
			"Id": "` + vpn1ContainerID + `",
			"Name": "/vpn-1",
			"Args": ["--token", "fake-secret"],
			"State": {"Status": "running", "Pid": 1190},
			"HostConfig": {"NetworkMode": "net-1"},
			"Config": {
				"Env": ["HTTP_PROXY=http://user:secret@proxy-1:3128", "no_proxy=localhost", "API_KEY=fake-secret"],
				"Labels": {"password": "fake-secret"}
			},
			"NetworkSettings": {"Networks": {"net-1": {"IPAddress": "172.18.0.2", "MacAddress": "02:42:ac:12:00:02"}}}
		}`,
		"GET /v1.44/containers/" + app1ContainerID + "/json": `{
			"Id": "` + app1ContainerID + `",
			"Name": "/app-1",
			"State": {"Status": "exited", "Pid": 0},
			"HostConfig": {"NetworkMode": "container:` + vpn1ContainerID + `"},
			"Config": {"Env": null},
			"NetworkSettings": {"Networks": {}}
		}`,
		"GET /v1.44/containers/" + app2ContainerID + "/json": `{
			"Id": "` + app2ContainerID + `",
			"Name": "/app-2",
			"State": {"Status": "running", "Pid": 9999},
			"HostConfig": {"NetworkMode": "bridge"},
			"Config": {"Env": []},
			"NetworkSettings": {"Networks": {"bridge": {"IPAddress": "172.17.0.2"}}}
		}`,
		"GET /v1.44/networks": `[
			{"Name": "bridge", "Id": "fake-network-id", "Driver": "bridge", "Internal": false, "IPAM": {"Config": [{"Subnet": "172.17.0.0/16", "Gateway": "172.17.0.1"}]}, "Labels": {"password": "fake-secret"}},
			{"Name": "net-1", "Driver": "bridge", "Internal": true, "IPAM": {"Config": [{"Subnet": "172.18.0.0/16"}]}}
		]`,
	}

	routes := http.NewServeMux()
	for pattern, responseBody := range responses {
		routes.HandleFunc(pattern, func(writer http.ResponseWriter, _ *http.Request) {
			_, _ = writer.Write([]byte(responseBody))
		})
	}
	server := httptest.NewServer(routes)
	t.Cleanup(server.Close)
	return docker.NewClient(config.DockerEndpoint{Network: "tcp", Address: server.Listener.Addr().String()})
}

func snapshotPaths(t *testing.T, folder string) []string {
	var paths []string
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		relativePath, err := filepath.Rel(folder, path)
		paths = append(paths, filepath.ToSlash(relativePath))
		return err
	})
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("WalkDir: %v", err)
	}
	slices.Sort(paths)
	return paths
}

func assertModes(t *testing.T, folder string, wantFolderMode, wantFileMode fs.FileMode) {
	err := filepath.WalkDir(folder, func(path string, entry fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		info, err := entry.Info()
		if err != nil {
			return err
		}
		if !entry.IsDir() && info.Mode().Perm() != wantFileMode {
			t.Errorf("%s has mode %v, want %v", path, info.Mode().Perm(), wantFileMode)
		}
		if entry.IsDir() && info.Mode().Perm() != wantFolderMode {
			t.Errorf("%s has mode %v, want %v", path, info.Mode().Perm(), wantFolderMode)
		}
		return nil
	})
	if err != nil {
		t.Fatalf("WalkDir: %v", err)
	}
}

func readFile(t *testing.T, path string) []byte {
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}
	return contents
}
