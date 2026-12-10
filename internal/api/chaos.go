package api

import (
	"encoding/json"
	"net/http"
	"strings"

	"github.com/lathuthavarajah/whop/internal/chaos"
)

// MountChaosLab attaches POST /api/v1/chaos/run and POST /api/v1/chaos/reset
// so the embedded dashboard can run live signed fault scenarios.
func (s *Server) MountChaosLab(runner *chaos.Runner) {
	if runner == nil {
		return
	}
	s.mux.HandleFunc("POST /api/v1/chaos/run", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Scenario string `json:"scenario"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			writeJSONError(w, http.StatusBadRequest, "invalid json body")
			return
		}
		name := strings.TrimSpace(body.Scenario)
		if name == "" {
			writeJSONError(w, http.StatusBadRequest, "scenario is required")
			return
		}
		rep, err := runner.RunScenario(r.Context(), name)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, rep)
	})

	s.mux.HandleFunc("POST /api/v1/chaos/reset", func(w http.ResponseWriter, r *http.Request) {
		if err := runner.Reset(r.Context()); err != nil {
			writeJSONError(w, http.StatusInternalServerError, err.Error())
			return
		}
		writeJSON(w, http.StatusOK, map[string]string{"status": "reset"})
	})
}
