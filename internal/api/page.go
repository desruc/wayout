package api

import (
	"bytes"
	"io/fs"
	"net/http"
	"strings"
	"time"
)

const pageContentSecurityPolicy = "default-src 'self'; img-src 'self' data:"

func servePage(files fs.FS) http.Handler {
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		name := strings.TrimPrefix(request.URL.Path, "/")
		if name == "" {
			name = "index.html"
		}
		content, err := fs.ReadFile(files, name)
		if err != nil {
			http.NotFound(writer, request)
			return
		}
		header := writer.Header()
		header.Set("Content-Security-Policy", pageContentSecurityPolicy)
		header.Set("Referrer-Policy", "no-referrer")
		header.Set("X-Content-Type-Options", "nosniff")
		header.Set("Cache-Control", "no-store")
		http.ServeContent(writer, request, name, time.Time{}, bytes.NewReader(content))
	})
}
