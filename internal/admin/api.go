package admin

import (
	"encoding/json"
	"net/http"

	"cosmossdk.io/log"
	"github.com/gorilla/mux"
)

// RegisterRoutes registers admin HTTP routes on the given mux router.
func RegisterRoutes(
	router *mux.Router,
	getAdmin func() *Admin,
	logger log.Logger,
) {
	h := &apiHandler{getAdmin: getAdmin, logger: logger, router: router}
	router.HandleFunc("/api/voting-config", h.handleGetVotingConfig).Methods("GET", "OPTIONS")
	router.HandleFunc("/api/pir-update-proposal", h.handlePIRUpdateProposal).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/pir-update-prs", h.handlePIRUpdatePR).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/sign-config-entry", h.handleSignConfigEntry).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/config-prs", h.handleCreateConfigPR).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/register-validator", h.handleRegisterValidator).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/pending-validators", h.handleGetPendingValidators).Methods("GET", "OPTIONS")
	router.HandleFunc("/api/register-delegate", h.handleRegisterDelegate).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/pending-delegates", h.handleGetPendingDelegates).Methods("GET", "OPTIONS")
}

type apiHandler struct {
	getAdmin func() *Admin
	logger   log.Logger
	// router serves the node's own REST routes, which the delegate queue
	// reads in process (see liveDelegateIndex).
	router http.Handler
}

func corsHeaders(w http.ResponseWriter) {
	w.Header().Set("Access-Control-Allow-Origin", "*")
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type")
}

func (h *apiHandler) handleGetVotingConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method == "OPTIONS" {
		corsHeaders(w)
		w.WriteHeader(204)
		return
	}
	a := h.getAdmin()
	if a == nil {
		corsHeaders(w)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(503)
		json.NewEncoder(w).Encode(map[string]string{"error": "admin server not initialized"})
		return
	}
	cfg, err := a.GetVotingConfig()
	if err != nil {
		corsHeaders(w)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(502)
		json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
		h.logger.Error("get voting config", "error", err)
		return
	}
	corsHeaders(w)
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(cfg)
}
