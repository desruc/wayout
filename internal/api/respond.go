package api

import (
	"encoding/json"
	"net/http"
)

type errorBody struct {
	Error string `json:"error"`
}

func (endpoints endpoints) writeJSON(writer http.ResponseWriter, status int, body any) {
	encodedBody, err := json.Marshal(body)
	if err != nil {
		endpoints.logger.Error("couldn't encode a response", "error", err)
		status = http.StatusInternalServerError
		encodedBody = []byte(`{"error":"couldn't encode the response"}`)
	}
	header := writer.Header()
	header.Set("Content-Type", "application/json")
	header.Set("X-Content-Type-Options", "nosniff")
	header.Set("Cache-Control", "no-store")
	writer.WriteHeader(status)
	_, _ = writer.Write(append(encodedBody, '\n'))
}

func (endpoints endpoints) writeError(writer http.ResponseWriter, status int, message string) {
	endpoints.writeJSON(writer, status, errorBody{Error: message})
}

func (endpoints endpoints) writeReadError(writer http.ResponseWriter, err error) {
	endpoints.logger.Error("couldn't answer a request, because reading the database failed", "error", err)
	endpoints.writeError(writer, http.StatusInternalServerError, "couldn't read the database")
}
