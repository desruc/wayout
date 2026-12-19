package snapshottest

import (
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/desruc/wayout/internal/config"
)

func ServeDocker(t *testing.T, snapshotFolder string) config.DockerEndpoint {
	t.Helper()
	dockerRoutes := http.NewServeMux()
	dockerRoutes.HandleFunc("GET /v1.44/containers/json", func(writer http.ResponseWriter, request *http.Request) {
		http.ServeFile(writer, request, filepath.Join(snapshotFolder, "docker", "containers.json"))
	})
	dockerRoutes.HandleFunc("GET /v1.44/containers/{id}/json", func(writer http.ResponseWriter, request *http.Request) {
		http.ServeFile(writer, request, filepath.Join(snapshotFolder, "docker", "containers", filepath.Base(request.PathValue("id"))+".json"))
	})
	server := httptest.NewServer(dockerRoutes)
	t.Cleanup(server.Close)
	return config.DockerEndpoint{Network: "tcp", Address: server.Listener.Addr().String()}
}
