package api

import (
	"encoding/json"
	"net/http"
)

func Endpoints() []string {
	return []string{
		"     /api/…                   Recall API(未实现, 501)",
	}
}

func Register(mux *http.ServeMux) {
	mux.HandleFunc("/api/", notImplemented)
}

func notImplemented(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(http.StatusNotImplemented)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": "not implemented", "path": r.URL.Path})
}
