package admin

import (
	"encoding/json"
	"net/http"

	"cosmossdk.io/log"
	"github.com/gorilla/mux"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// RegisterRoutes registers admin HTTP routes on the given mux router.
func RegisterRoutes(
	router *mux.Router,
	getAdmin func() *Admin,
	logger log.Logger,
) {
	h := &apiHandler{getAdmin: getAdmin, logger: logger}
	router.HandleFunc("/api/voting-config", h.handleGetVotingConfig).Methods("GET", "OPTIONS")
	router.HandleFunc("/api/pir-update-proposal", h.handlePIRUpdateProposal).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/pir-update-prs", h.handlePIRUpdatePR).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/sign-config-entry", h.handleSignConfigEntry).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/config-prs", h.handleCreateConfigPR).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/register-validator", h.handleRegisterValidator).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/pending-validators", h.handleGetPendingValidators).Methods("GET", "OPTIONS")
}

// RegisterDelegateRoutes registers the pending delegate queue's routes on
// router, which also serves the node's own REST routes that the queue reads
// in process. chainID is the node's chain ID, which every registration
// request must name.
func RegisterDelegateRoutes(router *mux.Router, getAdmin func() *Admin, chainID string, logger log.Logger) {
	h := &apiHandler{getAdmin: getAdmin, logger: logger, router: router, chainID: chainID}
	router.HandleFunc("/api/register-delegate", requireProxyEnabled(h.handleRegisterDelegate)).Methods("POST", "OPTIONS")
	router.HandleFunc("/api/pending-delegates", requireProxyEnabled(h.handleGetPendingDelegates)).Methods("GET", "OPTIONS")
}

// requireProxyEnabled answers 404 instead of calling next unless
// types.ProxyDelegationEnabled is set, as the chain's proxy delegation
// routes do while dormant, so the delegate queue takes no requests the
// chain can't register.
func requireProxyEnabled(next http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if !types.ProxyDelegationEnabled {
			jsonError(w, "proxy delegation is not enabled", http.StatusNotFound)
			return
		}
		next(w, r)
	}
}

type apiHandler struct {
	getAdmin func() *Admin
	logger   log.Logger
	// router serves the node's own REST routes, which the delegate queue
	// reads in process (see liveDelegateIndex).
	router http.Handler
	// chainID is the node's chain ID, which a delegate request must name.
	chainID string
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
