package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestPageIsServedWithItsContentSecurityPolicy(t *testing.T) {
	tests := []struct {
		path            string
		wantContentType string
		wantBody        string
	}{
		{"/", "text/html; charset=utf-8", "<!DOCTYPE html>"},
		{"/app.js", "text/javascript; charset=utf-8", "import"},
		{"/style.css", "text/css; charset=utf-8", ":root"},
		{"/vendor/echarts/echarts.min.js", "text/javascript; charset=utf-8", "Licensed to the Apache Software Foundation"},
	}

	for _, test := range tests {
		t.Run(test.path, func(t *testing.T) {
			recorder := httptest.NewRecorder()

			newHandler(endpoints{logger: discardLogger}).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, test.path, nil))

			if recorder.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", recorder.Code)
			}
			if got := recorder.Header().Get("Content-Type"); got != test.wantContentType {
				t.Errorf("content type = %q, want %q", got, test.wantContentType)
			}
			if got := recorder.Header().Get("Content-Security-Policy"); got != "default-src 'self'; img-src 'self' data:" {
				t.Errorf("content security policy = %q, want only the server's own files and data images", got)
			}
			if got := recorder.Header().Get("Referrer-Policy"); got != "no-referrer" {
				t.Errorf("Referrer-Policy = %q, want no-referrer, so following a link off the page doesn't tell the other site the server's address", got)
			}
			if got := recorder.Header().Get("X-Content-Type-Options"); got != "nosniff" {
				t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
			}
			if !strings.Contains(recorder.Body.String(), test.wantBody) {
				t.Errorf("body doesn't contain %q", test.wantBody)
			}
		})
	}
}

func TestPageServesNoDirectoriesOrMissingFiles(t *testing.T) {
	for _, path := range []string{"/vendor/", "/vendor/echarts", "/missing.js", "/api/missing"} {
		t.Run(path, func(t *testing.T) {
			recorder := httptest.NewRecorder()

			newHandler(endpoints{logger: discardLogger}).ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, path, nil))

			if recorder.Code != http.StatusNotFound {
				t.Errorf("status = %d, want 404", recorder.Code)
			}
		})
	}
}
