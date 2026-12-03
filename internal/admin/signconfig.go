package admin

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"

	"github.com/valargroup/vote-sdk/internal/votingconfig"
)

type signConfigEntryRequest struct {
	RoundID     string                 `json:"round_id"`
	EaPK        string                 `json:"ea_pk"`
	AuthVersion int                    `json:"auth_version"`
	CryptoSuite uint32                 `json:"crypto_suite,omitempty"`
	PIRLayout   votingconfig.PIRLayout `json:"pir_layout"`
}

type signConfigEntryResponse struct {
	CanonicalPayloadB64 string `json:"canonical_payload_b64"`
	SignedPayloadHash   string `json:"signed_payload_hash"`
	AuthVersion         int    `json:"auth_version"`
}

func (h *apiHandler) handleSignConfigEntry(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodOptions {
		corsHeaders(w)
		w.WriteHeader(http.StatusNoContent)
		return
	}

	var body signConfigEntryRequest
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, "invalid JSON body", http.StatusBadRequest)
		return
	}
	// Only auth_version 2 (suite 0) and 3 (suite 1) payloads may be minted:
	// v1 signatures do not bind the round id and are replayable across rounds.
	if body.AuthVersion != votingconfig.AuthVersionV2 && body.AuthVersion != votingconfig.AuthVersionV3 {
		jsonError(w, "unsupported auth_version; sign auth_version 2 or 3 entries", http.StatusBadRequest)
		return
	}
	if err := votingconfig.ValidateRoundID(body.RoundID); err != nil {
		jsonError(w, "round_id must be 64 lowercase hex characters", http.StatusBadRequest)
		return
	}
	if err := votingconfig.ValidatePIRLayout(body.PIRLayout); err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}

	payload, err := votingconfig.EntryPayload(body.RoundID, votingconfig.RoundEntry{
		AuthVersion: body.AuthVersion,
		CryptoSuite: body.CryptoSuite,
		EaPK:        body.EaPK,
	}, body.PIRLayout)
	if err != nil {
		jsonError(w, err.Error(), http.StatusBadRequest)
		return
	}
	hash := votingconfig.SignedPayloadHash(payload)
	jsonResponse(w, signConfigEntryResponse{
		CanonicalPayloadB64: base64.StdEncoding.EncodeToString(payload),
		SignedPayloadHash:   hex.EncodeToString(hash[:]),
		AuthVersion:         body.AuthVersion,
	}, http.StatusOK)
}
