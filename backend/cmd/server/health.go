package main

import (
	"encoding/json"
	"net/http"
)

// healthHandler answers container and uptime checks. Only a broken database makes the service unhealthy:
// without storage it still accepts pushes and serves cached images, and restarting it would not help.
func healthHandler(pingDB func() error, storageDown func() bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			http.Error(w, "Method not allowed", http.StatusMethodNotAllowed)
			return
		}
		res := map[string]string{"status": "ok", "storage": "ok"}
		code := http.StatusOK
		if storageDown() {
			res["storage"] = "unavailable"
		}
		if pingDB() != nil {
			res["status"] = "database unavailable"
			code = http.StatusServiceUnavailable
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(code)
		_ = json.NewEncoder(w).Encode(res)
	}
}
