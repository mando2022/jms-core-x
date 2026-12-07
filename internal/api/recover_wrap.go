package api

import (
	"encoding/json"
	"net/http"
)

// recoverWrap ensures a single handler panic never kills the whole backend process.
// This is critical for Topology UI, where malformed data or empty DB states must not
// crash the server and break all other pages.
func recoverWrap(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if rec := recover(); rec != nil {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(http.StatusInternalServerError)
				_ = json.NewEncoder(w).Encode(map[string]any{
					"ok":    false,
					"error": "panic_recovered",
				})
			}
		}()
		h(w, r)
	}
}
