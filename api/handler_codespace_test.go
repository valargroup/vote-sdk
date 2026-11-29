package api

import (
	"encoding/hex"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// These tests pin the bodies deployed clients decode with deny_unknown_fields:
// without X-Svote-Codespace: 1 the existing endpoints answer exactly as
// before, and with it they add codespace (docs/proxy-delegation/contracts-v1.md
// §0).

// cometBroadcastStub answers every broadcast_tx_sync with result, a CometBFT
// ResultBroadcastTx JSON object.
func cometBroadcastStub(t *testing.T, result string) *httptest.Server {
	t.Helper()
	comet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":` + result + `}`))
	}))
	t.Cleanup(comet.Close)
	return comet
}

// TestBroadcastBodiesCodespace pins the exact bodies of the broadcast writer
// every submission endpoint shares, for an accepted and a rejected tx, with
// and without a batch_digest: today's bytes unless the request sends the
// header as "1", and the same bytes with codespace when it does.
func TestBroadcastBodiesCodespace(t *testing.T) {
	batch := validHandlerBatch()
	digest := `,"batch_digest":"` + hex.EncodeToString(types.ComputeCastVoteBatchSighash(batch)) + `"`
	for _, c := range []struct {
		name, result      string
		status            int
		legacy, codespace string
	}{
		{"accepted", `{"code":0,"data":"","log":"","codespace":"","hash":"ABC123"}`, http.StatusOK,
			`{"tx_hash":"ABC123","code":0`, `{"tx_hash":"ABC123","code":0,"codespace":""`},
		{"rejected", `{"code":2,"data":"","log":"nullifier already spent","codespace":"vote","hash":"ABC123"}`, http.StatusUnprocessableEntity,
			`{"tx_hash":"ABC123","code":2,"log":"nullifier already spent"`, `{"tx_hash":"ABC123","code":2,"codespace":"vote","log":"nullifier already spent"`},
	} {
		handler := NewHandler(HandlerConfig{CometRPCEndpoint: cometBroadcastStub(t, c.result).URL})
		for _, m := range []struct {
			msg    types.VoteMessage
			digest string
		}{{validHandlerBatch().Votes[0], ""}, {batch, digest}} {
			for header, want := range map[string]string{"": c.legacy, "0": c.legacy, "true": c.legacy, "1": c.codespace} {
				req := httptest.NewRequest(http.MethodPost, "/", nil)
				if header != "" {
					req.Header.Set(codespaceHeader, header)
				}
				rec := httptest.NewRecorder()
				handler.broadcastVoteTx(rec, req, m.msg, clientDelegationKeyNotApplicable)
				require.Equal(t, c.status, rec.Code, rec.Body.String())
				require.Equal(t, want+m.digest+"}\n", rec.Body.String(), "%s %T, header %q", c.name, m.msg, header)
			}
		}
	}
}

// TestTxStatusCodespaceHeader pins /tx/{hash}'s keys without the header and
// checks that the header adds the result's codespace.
func TestTxStatusCodespaceHeader(t *testing.T) {
	comet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"jsonrpc":"2.0","id":1,"result":{"height":"42","tx_result":{"code":2,"codespace":"vote","log":"nullifier already spent","events":[]}}}`))
	}))
	defer comet.Close()
	router := mux.NewRouter()
	NewHandler(HandlerConfig{CometRPCEndpoint: comet.URL}).RegisterTxRoutes(router)

	path := "/shielded-vote/v1/tx/" + strings.Repeat("AB", 32)
	legacy := httptest.NewRecorder()
	router.ServeHTTP(legacy, httptest.NewRequest(http.MethodGet, path, nil))
	require.Equal(t, http.StatusUnprocessableEntity, legacy.Code)
	require.Equal(t, `{"code":2,"events":[],"height":"42","log":"nullifier already spent"}`+"\n", legacy.Body.String())

	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.Header.Set(codespaceHeader, "1")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	require.Equal(t, http.StatusUnprocessableEntity, rec.Code)
	require.Equal(t, `{"code":2,"codespace":"vote","events":[],"height":"42","log":"nullifier already spent"}`+"\n", rec.Body.String())
}

// TestBroadcastResultFromTxStatusKeepsCodespace checks that a result rebuilt
// from /tx after an ambiguous or duplicate broadcast keeps its codespace.
func TestBroadcastResultFromTxStatusKeepsCodespace(t *testing.T) {
	result := broadcastResultFromTxStatus("ABC", &txStatusResult{Code: 2, Codespace: types.ModuleName, Log: "spent"})
	require.Equal(t, &BroadcastResult{TxHash: "ABC", Code: 2, Codespace: types.ModuleName, Log: "spent"}, result)
}
