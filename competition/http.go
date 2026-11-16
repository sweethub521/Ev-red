package competition

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
)

const maxRequestBytes = 2 << 20

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func writeError(w http.ResponseWriter, err error) {
	var serviceErr *ServiceError
	if errors.As(err, &serviceErr) {
		writeJSON(w, serviceErr.Status, map[string]any{
			"error": map[string]string{"code": serviceErr.Code, "message": serviceErr.Message},
		})
		return
	}
	writeJSON(w, http.StatusInternalServerError, map[string]any{
		"error": map[string]string{"code": "internal_error", "message": "internal competition service error"},
	})
}

func decodeRequest(w http.ResponseWriter, r *http.Request, dst any) error {
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBytes)
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(dst); err != nil {
		return problem(400, "invalid_json", "invalid JSON body: %v", err)
	}
	if err := decoder.Decode(&struct{}{}); err != io.EOF {
		return problem(400, "invalid_json", "request body must contain one JSON value")
	}
	return nil
}

// RouteHooks connect generic competition scheduling to ARTEX's native task
// admission lifecycle. Other embedders can keep using RegisterRoutes.
type RouteHooks struct {
	LeaseCreated   func(matchID string, lease Lease) error
	LeaseCompleted func(matchID string, lease Lease)
}

// RegisterRoutes mounts competition endpoints on ARTEX's authenticated API mux.
func RegisterRoutes(mux *http.ServeMux, service *Service) {
	RegisterRoutesWithHooks(mux, service, RouteHooks{})
}

func RegisterRoutesWithHooks(mux *http.ServeMux, service *Service, hooks RouteHooks) {
	mux.HandleFunc("GET /api/competition/matches", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, service.ListMatches())
	})
	mux.HandleFunc("POST /api/competition/matches", func(w http.ResponseWriter, r *http.Request) {
		var request CreateMatchRequest
		if err := decodeRequest(w, r, &request); err != nil {
			writeError(w, err)
			return
		}
		match, err := service.CreateMatch(request)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, match)
	})
	mux.HandleFunc("GET /api/competition/matches/{id}", func(w http.ResponseWriter, r *http.Request) {
		match, err := service.GetMatch(r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, match)
	})
	mux.HandleFunc("POST /api/competition/matches/{id}/start", func(w http.ResponseWriter, r *http.Request) {
		match, err := service.StartMatch(r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, match)
	})
	mux.HandleFunc("POST /api/competition/matches/{id}/finish", func(w http.ResponseWriter, r *http.Request) {
		match, err := service.FinishMatch(r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, match)
	})
	mux.HandleFunc("POST /api/competition/matches/{id}/flags", func(w http.ResponseWriter, r *http.Request) {
		var request FlagSubmission
		if err := decodeRequest(w, r, &request); err != nil {
			writeError(w, err)
			return
		}
		result, err := service.SubmitFlag(r.PathValue("id"), request)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, result)
	})
	mux.HandleFunc("POST /api/competition/matches/{id}/evidence", func(w http.ResponseWriter, r *http.Request) {
		var request EvidenceInput
		if err := decodeRequest(w, r, &request); err != nil {
			writeError(w, err)
			return
		}
		result, err := service.RecordEvidence(r.PathValue("id"), request)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, result)
	})
	mux.HandleFunc("POST /api/competition/matches/{id}/work", func(w http.ResponseWriter, r *http.Request) {
		var request WorkInput
		if err := decodeRequest(w, r, &request); err != nil {
			writeError(w, err)
			return
		}
		work, err := service.EnqueueWork(r.PathValue("id"), request)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, work)
	})
	mux.HandleFunc("POST /api/competition/matches/{id}/scheduler/next", func(w http.ResponseWriter, r *http.Request) {
		var request LeaseRequest
		if r.ContentLength != 0 {
			if err := decodeRequest(w, r, &request); err != nil {
				writeError(w, err)
				return
			}
		}
		lease, err := service.NextLease(r.PathValue("id"), request)
		if err != nil {
			writeError(w, err)
			return
		}
		if lease == nil {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if hooks.LeaseCreated != nil {
			if err := hooks.LeaseCreated(r.PathValue("id"), *lease); err != nil {
				_ = service.ReleaseLease(r.PathValue("id"), lease.ID, err.Error())
				writeError(w, err)
				return
			}
		}
		writeJSON(w, http.StatusCreated, lease)
	})
	mux.HandleFunc("POST /api/competition/matches/{id}/leases/{leaseID}/complete", func(w http.ResponseWriter, r *http.Request) {
		var request CompleteLeaseRequest
		if err := decodeRequest(w, r, &request); err != nil {
			writeError(w, err)
			return
		}
		lease, err := service.CompleteLease(r.PathValue("id"), r.PathValue("leaseID"), request)
		if err != nil {
			writeError(w, err)
			return
		}
		if hooks.LeaseCompleted != nil {
			hooks.LeaseCompleted(r.PathValue("id"), lease)
		}
		writeJSON(w, http.StatusOK, lease)
	})
	mux.HandleFunc("POST /api/competition/matches/{id}/leases/{leaseID}/renew", func(w http.ResponseWriter, r *http.Request) {
		var request RenewLeaseRequest
		if err := decodeRequest(w, r, &request); err != nil {
			writeError(w, err)
			return
		}
		lease, err := service.RenewLease(r.PathValue("id"), r.PathValue("leaseID"), request)
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, lease)
	})
	mux.HandleFunc("GET /api/competition/matches/{id}/budget", func(w http.ResponseWriter, r *http.Request) {
		budget, err := service.Budget(r.PathValue("id"))
		if err != nil {
			writeError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, budget)
	})
	mux.HandleFunc("GET /api/competition/matches/{id}/export", func(w http.ResponseWriter, r *http.Request) {
		data, contentType, filename, err := service.Export(r.PathValue("id"), r.URL.Query().Get("format"))
		if err != nil {
			writeError(w, err)
			return
		}
		w.Header().Set("Content-Type", contentType)
		w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filename))
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write(data)
	})
}
