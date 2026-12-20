package api

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/desruc/wayout/internal/config"
	"github.com/desruc/wayout/internal/logging"
	"github.com/desruc/wayout/internal/namer"
)

var discardLogger = slog.New(slog.DiscardHandler)

func TestHandlerAnswersOnlyReads(t *testing.T) {
	tests := []struct {
		method     string
		wantStatus int
		wantBody   string
	}{
		{http.MethodGet, http.StatusOK, `{"status":"ok"}` + "\n"},
		{http.MethodHead, http.StatusOK, `{"status":"ok"}` + "\n"},
		{http.MethodPost, http.StatusMethodNotAllowed, `{"error":"only GET and HEAD are allowed"}` + "\n"},
	}

	for _, test := range tests {
		t.Run(test.method, func(t *testing.T) {
			recorder := httptest.NewRecorder()

			newHandler(endpoints{logger: discardLogger}).ServeHTTP(recorder, httptest.NewRequest(test.method, "/healthz", nil))

			if recorder.Code != test.wantStatus {
				t.Errorf("status = %d, want %d", recorder.Code, test.wantStatus)
			}
			if got := recorder.Body.String(); got != test.wantBody {
				t.Errorf("body = %q, want %q", got, test.wantBody)
			}
			if got := recorder.Header().Get("Content-Type"); got != "application/json" {
				t.Errorf("content type = %q, want application/json", got)
			}
			if test.wantStatus == http.StatusMethodNotAllowed && recorder.Header().Get("Allow") != "GET, HEAD" {
				t.Errorf("allow = %q, want GET, HEAD", recorder.Header().Get("Allow"))
			}
		})
	}
}

func TestListenFailsWhenThePortIsTaken(t *testing.T) {
	takenListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = takenListener.Close() })

	_, err = Listen(config.Config{Listen: takenListener.Addr().String()}, nil, namer.Unnamed{}, discardLogger)

	if err == nil || !strings.Contains(err.Error(), "set WAYOUT_LISTEN to a free port") {
		t.Errorf("error = %v, want one that says to set WAYOUT_LISTEN", err)
	}
}

func TestServeFinishesRunningRequestsWhenStopped(t *testing.T) {
	server, err := Listen(config.Config{Listen: "127.0.0.1:0"}, nil, namer.Unnamed{}, discardLogger)
	if err != nil {
		t.Fatal(err)
	}
	requestStarted := make(chan struct{})
	releaseRequest := make(chan struct{})
	server.httpServer.Handler = http.HandlerFunc(func(writer http.ResponseWriter, _ *http.Request) {
		close(requestStarted)
		<-releaseRequest
		_, _ = io.WriteString(writer, "finished")
	})
	shutdownStarted := make(chan struct{})
	server.httpServer.RegisterOnShutdown(func() { close(shutdownStarted) })
	ctx, stop := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- server.Serve(ctx) }()

	responseBody := make(chan string, 1)
	go func() {
		response, err := http.Get("http://" + server.listener.Addr().String() + "/")
		if err != nil {
			responseBody <- err.Error()
			return
		}
		defer func() { _ = response.Body.Close() }()
		body, _ := io.ReadAll(response.Body)
		responseBody <- string(body)
	}()
	<-requestStarted
	stop()
	select {
	case <-shutdownStarted:
	case err := <-served:
		t.Fatalf("Serve = %v before the running request finished, want it to wait", err)
	}
	close(releaseRequest)

	if got := <-responseBody; got != "finished" {
		t.Errorf("response = %q, want the running request to finish", got)
	}
	if err := <-served; err != nil {
		t.Errorf("Serve = %v, want nil", err)
	}
}

func TestServeLogsHTTPErrorsWithoutTheClientAddress(t *testing.T) {
	var output bytes.Buffer
	server, err := Listen(config.Config{Listen: "127.0.0.1:0"}, nil, namer.Unnamed{}, logging.New(&output, slog.LevelInfo))
	if err != nil {
		t.Fatal(err)
	}
	server.httpServer.Handler = http.HandlerFunc(func(http.ResponseWriter, *http.Request) { panic("handler failed") })
	ctx, stop := context.WithCancel(t.Context())
	served := make(chan error, 1)
	go func() { served <- server.Serve(ctx) }()

	if response, err := http.Get("http://" + server.listener.Addr().String() + "/"); err == nil {
		_ = response.Body.Close()
	}
	stop()
	if err := <-served; err != nil {
		t.Fatalf("Serve = %v, want nil", err)
	}

	if !strings.Contains(output.String(), "http: panic serving <redacted>:") {
		t.Errorf("log = %q, want net/http's panic line with the client's address redacted", output.String())
	}
	if strings.Contains(output.String(), "127.0.0.1") {
		t.Errorf("log = %q, want no client address", output.String())
	}
}
