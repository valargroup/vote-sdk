package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
)

// TestTxStatusCodespaceHeader pins /tx/{hash}'s keys without the header,
// which deployed clients decode strictly, and checks that
// X-Svote-Codespace: 1 adds the result's codespace
// (docs/proxy-delegation/contracts-v1.md §0).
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
