package api

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"time"
)

const (
	readHeaderTimeout = 5 * time.Second
	idleTimeout       = 60 * time.Second
	drainTimeout      = 5 * time.Second
)

type Server struct {
	httpServer *http.Server
	listener   net.Listener
	logger     *slog.Logger
}

func Listen(address string, logger *slog.Logger) (*Server, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, fmt.Errorf("can't serve the page and API, so Wayout won't start collecting without them; set WAYOUT_LISTEN to a free port: %w", err)
	}
	return &Server{
		httpServer: &http.Server{
			Handler:           newHandler(logger),
			ReadHeaderTimeout: readHeaderTimeout,
			IdleTimeout:       idleTimeout,
			// net/http's own error lines, such as a handler panic, name the
			// client's address, so they go through the scrubbing logger.
			ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
		},
		listener: listener,
		logger:   logger,
	}, nil
}

func (server *Server) Serve(ctx context.Context) error {
	served := make(chan error, 1)
	go func() { served <- server.httpServer.Serve(server.listener) }()
	server.logger.Info("serving the page and API", "port", server.listener.Addr().(*net.TCPAddr).Port)

	select {
	case err := <-served:
		return fmt.Errorf("serving the page and API stopped: %w", err)
	case <-ctx.Done():
	}

	drainContext, cancelDrain := context.WithTimeout(context.WithoutCancel(ctx), drainTimeout)
	defer cancelDrain()
	if err := server.httpServer.Shutdown(drainContext); err != nil {
		server.logger.Warn("closed requests that were still running when stopping", "waited", drainTimeout)
		if err := server.httpServer.Close(); err != nil {
			return err
		}
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func newHandler(logger *slog.Logger) http.Handler {
	endpoints := endpoints{logger: logger}
	routes := http.NewServeMux()
	routes.HandleFunc("GET /healthz", endpoints.serveHealth)
	return endpoints.allowOnlyReads(routes)
}

type endpoints struct {
	logger *slog.Logger
}

type health struct {
	Status string `json:"status"`
}

func (endpoints endpoints) serveHealth(writer http.ResponseWriter, _ *http.Request) {
	endpoints.writeJSON(writer, http.StatusOK, health{Status: "ok"})
}

func (endpoints endpoints) allowOnlyReads(next http.Handler) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method != http.MethodGet && request.Method != http.MethodHead {
			writer.Header().Set("Allow", "GET, HEAD")
			endpoints.writeError(writer, http.StatusMethodNotAllowed, "only GET and HEAD are allowed")
			return
		}
		next.ServeHTTP(writer, request)
	})
}
