package server

import (
	"log"
	"net/http"
	"path/filepath"

	"github.com/Autumn-27/artex/competition"
)

// registerCompetitionRoutes keeps competition state under ARTEX's existing
// data directory. The routes are mounted on the normal /api mux, so the existing
// JWT and optional Basic Auth protections remain in force.
func (s *Server) registerCompetitionRoutes(mux *http.ServeMux) {
	service, err := competition.Open(filepath.Join(s.dataDir, "competition"))
	if err != nil {
		log.Printf("[competition] disabled: %v", err)
		mux.HandleFunc("/api/competition/", func(w http.ResponseWriter, _ *http.Request) {
			http.Error(w, "competition service unavailable", http.StatusServiceUnavailable)
		})
		return
	}
	competition.RegisterRoutes(mux, service)
}
