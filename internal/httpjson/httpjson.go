// Package httpjson reads and writes the JSON of the internal API.
package httpjson

import (
	"encoding/json"
	"mime"
	"net/http"
)

// Is says whether a request's body is declared as JSON.
func Is(r *http.Request) bool {
	mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	return err == nil && mt == "application/json"
}

// Write answers with v as JSON, never cached.
func Write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// WriteError answers with an error code and a message to show.
func WriteError(w http.ResponseWriter, status int, code, message string) {
	Write(w, status, map[string]string{"error": code, "message": message})
}
