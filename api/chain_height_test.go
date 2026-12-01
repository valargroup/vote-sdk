package api

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/cosmos/cosmos-sdk/client"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
	"google.golang.org/protobuf/proto"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// These tests pin, byte for byte, the two chain heights a 0x09 client reads
// (docs/proxy-delegation/contracts-v1.md §8): /height answers the node's last
// committed height, and /commitment-tree/{round_id}/latest adds block_height,
// the height its state was read at.

// chainHeightTestHeight is the last committed height of heightTestRouter's
// node.
const chainHeightTestHeight = 57

// heightTestRouter mounts the query routes of handler over a node at
// chainHeightTestHeight whose latest tree for every round is tree.
func heightTestRouter(t *testing.T, handler *Handler, tree *types.CommitmentTreeState) *mux.Router {
	t.Helper()
	router := mux.NewRouter()
	handler.RegisterQueryRoutes(router, client.Context{}.WithClient(&fakeQueryNode{
		height: chainHeightTestHeight,
		handle: func(path string, _ []byte) (proto.Message, error) {
			require.Equal(t, "/svote.v1.Query/LatestCommitmentTree", path)
			return &types.QueryLatestTreeResponse{Tree: tree}, nil
		},
	}))
	return router
}

// serveGET answers one GET request for path on router.
func serveGET(router http.Handler, path string) *httptest.ResponseRecorder {
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
	return rec
}

// TestLatestCommitmentTreeBody pins /latest's exact body: today's body with
// block_height, the height the query read, appended.
func TestLatestCommitmentTreeBody(t *testing.T) {
	path := "/shielded-vote/v1/commitment-tree/" + strings.Repeat("ab", 32) + "/latest"
	tree := &types.CommitmentTreeState{NextIndex: 5, Root: bytes.Repeat([]byte{0x01}, 32), Height: 42, NextIndexAtRoot: 5}
	rec := serveGET(heightTestRouter(t, NewHandler(HandlerConfig{}), tree), path)
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	require.Equal(t, `{"tree":{"next_index":5,"root":"AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=","height":42,"next_index_at_root":5},"block_height":"57"}`, rec.Body.String())
}

// TestHeightRoute pins GET /height's exact body: the node's last committed
// height as a decimal string.
func TestHeightRoute(t *testing.T) {
	rec := serveGET(heightTestRouter(t, NewHandler(HandlerConfig{}), nil), "/shielded-vote/v1/height")
	require.Equal(t, http.StatusOK, rec.Code)
	require.Equal(t, "application/json", rec.Header().Get("Content-Type"))
	require.Equal(t, `{"height":"57"}`+"\n", rec.Body.String())
}
