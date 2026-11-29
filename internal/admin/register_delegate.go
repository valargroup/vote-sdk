package admin

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/valargroup/vote-sdk/internal/votingconfig"
)

// registerDelegatePayloadWire is the text a delegate request's address signs
// with ADR-036 signArbitrary; its field order is the signed key order.
type registerDelegatePayloadWire struct {
	ChainID   string `json:"chain_id"`
	Address   string `json:"address"`
	Handle    string `json:"handle"`
	ProofURL  string `json:"proof_url"`
	Timestamp int64  `json:"timestamp"`
}

// registerDelegateBody is a POST /api/register-delegate request: a Keplr
// account asking coordinators to register it as a proxy delegate for an X
// handle, with the post that carries its marker.
type registerDelegateBody struct {
	registerDelegatePayloadWire
	Signature string `json:"signature"`
	PubKey    string `json:"pub_key"`
}

// xPostURL matches the URL of an X post on x.com or twitter.com, capturing
// the author's handle and the post id. A canonical post id is 1 to 20
// decimal digits with no leading zero (contracts-v1 §2.5).
var xPostURL = regexp.MustCompile(`^https://(?:x|twitter)\.com/([A-Za-z0-9_]{1,15})/status/([1-9][0-9]{0,19})$`)

// handleRegisterDelegate queues a delegate's signed registration request for
// coordinators, who read the post and propose MsgRegisterDelegate. It checks
// only the request's shape, that it names this node's chain, that the post
// URL names the requested handle, and the signature; nothing about the post
// itself. An address that already
// has a live registry entry is answered "registered" with its index.
func (h *apiHandler) handleRegisterDelegate(w http.ResponseWriter, r *http.Request) {
	if r.Method == "OPTIONS" {
		corsHeaders(w)
		w.WriteHeader(204)
		return
	}
	a := h.getAdmin()
	if a == nil || a.Store() == nil {
		jsonError(w, "admin server not initialized", 503)
		return
	}

	var body registerDelegateBody
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		jsonError(w, "invalid JSON body", 400)
		return
	}
	if body.Address == "" || body.Handle == "" || body.ProofURL == "" || body.Timestamp == 0 || body.Signature == "" || body.PubKey == "" {
		jsonError(w, "missing required fields", 400)
		return
	}
	// The chain ID is signed, so a request signed for another chain can't be
	// replayed here.
	if body.ChainID != h.chainID {
		jsonError(w, fmt.Sprintf("the request is for chain %q, but this node is on chain %q", body.ChainID, h.chainID), 400)
		return
	}
	now := time.Now().Unix()
	if abs64(now-body.Timestamp) > timestampWindowSecs {
		jsonError(w, "timestamp too far from server time (>5min)", 400)
		return
	}
	handle := strings.ToLower(body.Handle)
	if !votingconfig.IsDelegateHandle(handle) {
		jsonError(w, "handle must be 1 to 15 letters, digits or _", 400)
		return
	}
	m := xPostURL.FindStringSubmatch(body.ProofURL)
	if m == nil {
		jsonError(w, "proof_url must be https://x.com/<handle>/status/<id>", 400)
		return
	}
	if strings.ToLower(m[1]) != handle {
		jsonError(w, "proof_url is a post by another handle", 400)
		return
	}

	payloadBytes, err := marshalRegisterPayloadWire(body.registerDelegatePayloadWire)
	if err != nil {
		jsonError(w, "internal error", 500)
		return
	}
	if err := VerifyArbitrarySignature(body.Address, string(payloadBytes), body.Signature, body.PubKey); err != nil {
		jsonError(w, err.Error(), 401)
		return
	}

	index, registered, err := h.liveDelegateIndex(body.Address)
	if err != nil {
		jsonError(w, "chain lookup failed", 502)
		h.logger.Error("delegate lookup", "address", body.Address, "error", err)
		return
	}
	if registered {
		if err := a.Store().RemovePendingDelegate(body.Address); err != nil {
			h.logger.Error("remove registered pending delegate", "address", body.Address, "error", err)
		}
		jsonResponse(w, map[string]any{"status": "registered", "delegate_index": index}, 200)
		return
	}

	expiresAt := now + int64(PendingRegistrationTTL.Seconds())
	if err := a.Store().UpsertPendingDelegate(PendingDelegate{
		Address:     body.Address,
		Handle:      handle,
		ProofURL:    body.ProofURL,
		ProofID:     m[2],
		RequestedAt: now,
		ExpiresAt:   expiresAt,
	}); err != nil {
		jsonError(w, "internal error", 500)
		h.logger.Error("upsert pending delegate", "error", err)
		return
	}
	jsonResponse(w, map[string]any{"status": "pending", "expires_at": expiresAt}, 200)
}

// handleGetPendingDelegates lists the pending delegate queue, dropping rows
// whose address now has a live registry entry. A row whose lookup fails
// stays listed.
func (h *apiHandler) handleGetPendingDelegates(w http.ResponseWriter, r *http.Request) {
	if r.Method == "OPTIONS" {
		corsHeaders(w)
		w.WriteHeader(204)
		return
	}
	a := h.getAdmin()
	if a == nil || a.Store() == nil {
		jsonError(w, "admin server not initialized", 503)
		return
	}

	rows, err := a.Store().ListPendingDelegates()
	if err != nil {
		jsonError(w, "internal error", 500)
		h.logger.Error("list pending delegates", "error", err)
		return
	}
	out := make([]PendingDelegate, 0, len(rows))
	for _, d := range rows {
		_, registered, err := h.liveDelegateIndex(d.Address)
		if err != nil {
			h.logger.Error("delegate lookup", "address", d.Address, "error", err)
		}
		if registered {
			if err := a.Store().RemovePendingDelegate(d.Address); err != nil {
				h.logger.Error("remove registered pending delegate", "address", d.Address, "error", err)
			}
			continue
		}
		out = append(out, d)
	}
	jsonResponse(w, out, 200)
}

// liveDelegateIndex returns the index of address's live registry entry, read
// through the node's own REST route GET
// /shielded-vote/v1/delegates/by-address/{address} (contracts-v1 §8),
// served in process by the API router. A 404, which is also the dormant
// chain's answer, means the address has no live entry.
func (h *apiHandler) liveDelegateIndex(address string) (uint32, bool, error) {
	req, err := http.NewRequest(http.MethodGet, "/shielded-vote/v1/delegates/by-address/"+url.PathEscape(address), nil)
	if err != nil {
		return 0, false, err
	}
	rec := httptest.NewRecorder()
	h.router.ServeHTTP(rec, req)
	switch rec.Code {
	case http.StatusOK:
	case http.StatusNotFound:
		return 0, false, nil
	default:
		return 0, false, fmt.Errorf("HTTP %d: %s", rec.Code, strings.TrimSpace(rec.Body.String()))
	}
	var resp struct {
		Delegate struct {
			Index uint32 `json:"index"`
		} `json:"delegate"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &resp); err != nil {
		return 0, false, err
	}
	if resp.Delegate.Index == 0 {
		return 0, false, fmt.Errorf("the answer names no delegate index: %s", strings.TrimSpace(rec.Body.String()))
	}
	return resp.Delegate.Index, true, nil
}
