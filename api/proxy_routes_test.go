package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	errorsmod "cosmossdk.io/errors"
	abci "github.com/cometbft/cometbft/abci/types"
	cmtbytes "github.com/cometbft/cometbft/libs/bytes"
	rpcclient "github.com/cometbft/cometbft/rpc/client"
	coretypes "github.com/cometbft/cometbft/rpc/core/types"
	"github.com/cosmos/cosmos-sdk/client"
	sdkerrors "github.com/cosmos/cosmos-sdk/types/errors"
	"github.com/gorilla/mux"
	"github.com/stretchr/testify/require"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// These tests cover the proxy delegation REST routes
// (docs/proxy-delegation/contracts-v1.md §8): 404 while dormant, and with the
// gate open the registry queries.

// fakeQueryNode answers ABCI queries with handle. The client.CometRPC methods
// the query routes never call stay nil.
type fakeQueryNode struct {
	client.CometRPC
	handle func(path string, data []byte) (proto.Message, error)
	// height is the last committed height: ABCI Info reports it, and every
	// query reads at it, as BaseApp answers a latest-state query.
	height int64
}

// ABCIInfo reports height as the last committed height.
func (n *fakeQueryNode) ABCIInfo(context.Context) (*coretypes.ResultABCIInfo, error) {
	return &coretypes.ResultABCIInfo{Response: abci.ResponseInfo{LastBlockHeight: n.height}}, nil
}

// ABCIQueryWithOptions answers one query at height as BaseApp would: a gRPC
// status error becomes the SDK error BaseApp maps it to (NotFound to
// ErrKeyNotFound, InvalidArgument to ErrInvalidRequest), and a response is
// marshaled.
func (n *fakeQueryNode) ABCIQueryWithOptions(_ context.Context, path string, data cmtbytes.HexBytes, _ rpcclient.ABCIQueryOptions) (*coretypes.ResultABCIQuery, error) {
	resp, err := n.handle(path, data)
	if err != nil {
		var sdkErr error
		switch status.Code(err) {
		case codes.NotFound:
			sdkErr = errorsmod.Wrap(sdkerrors.ErrKeyNotFound, err.Error())
		case codes.InvalidArgument:
			sdkErr = errorsmod.Wrap(sdkerrors.ErrInvalidRequest, err.Error())
		default:
			sdkErr = errorsmod.Wrap(sdkerrors.ErrUnknownRequest, err.Error())
		}
		codespace, code, log := errorsmod.ABCIInfo(sdkErr, false)
		return &coretypes.ResultABCIQuery{Response: abci.ResponseQuery{Code: code, Codespace: codespace, Log: log, Height: n.height}}, nil
	}
	value, err := proto.Marshal(resp)
	if err != nil {
		return nil, err
	}
	return &coretypes.ResultABCIQuery{Response: abci.ResponseQuery{Value: value, Height: n.height}}, nil
}

// proxyRouter mounts a handler's tx and query routes, broadcasting to
// cometURL and querying through handle.
func proxyRouter(cometURL string, handle func(path string, data []byte) (proto.Message, error)) *mux.Router {
	handler := NewHandler(HandlerConfig{CometRPCEndpoint: cometURL})
	router := mux.NewRouter()
	handler.RegisterTxRoutes(router)
	handler.RegisterQueryRoutes(router, client.Context{}.WithClient(&fakeQueryNode{handle: handle}))
	return router
}

// TestProxyRoutesDormant checks that every proxy delegation route answers 404
// while dormant, before readiness, decoding or any broadcast or query.
func TestProxyRoutesDormant(t *testing.T) {
	proxytest.SkipUnlessDormant(t)
	comet := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("a dormant route broadcast")
	}))
	defer comet.Close()

	handler := NewHandler(HandlerConfig{
		CometRPCEndpoint: comet.URL,
		CryptoReadiness:  func() CryptoReadinessStatus { return CryptoReadinessStatus{Status: CryptoReadinessStatusWarming} },
	})
	router := mux.NewRouter()
	handler.RegisterTxRoutes(router)
	handler.RegisterQueryRoutes(router, client.Context{}.WithClient(&fakeQueryNode{handle: func(path string, _ []byte) (proto.Message, error) {
		t.Errorf("a dormant route queried %s", path)
		return nil, status.Error(codes.Internal, "unexpected query")
	}}))

	for _, req := range []*http.Request{
		httptest.NewRequest(http.MethodGet, "/shielded-vote/v1/delegates?start_after=1&limit=2", nil),
		httptest.NewRequest(http.MethodGet, "/shielded-vote/v1/delegates/1", nil),
		httptest.NewRequest(http.MethodGet, "/shielded-vote/v1/delegates/by-address/"+proxytest.Bech32(proxytest.Address("alice")), nil),
		httptest.NewRequest(http.MethodGet, "/shielded-vote/v1/delegates/by-handle/alice", nil),
		httptest.NewRequest(http.MethodGet, "/shielded-vote/v1/proxy-delegation-params", nil),
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		require.Equal(t, http.StatusNotFound, rec.Code, "%s %s", req.Method, req.URL)
		require.JSONEq(t, `{"error":"proxy delegation is not enabled"}`, rec.Body.String())
	}
}

// TestProxyQueryRoutes checks the query routes with the gate open: each
// maps its path and parameters onto its gRPC request, writes the response as
// snake_case JSON with entry addresses as sv1 strings, and maps NotFound to
// 404 and InvalidArgument to 400.
func TestProxyQueryRoutes(t *testing.T) {
	proxytest.SkipUnlessEnabled(t)
	address := proxytest.Bech32(proxytest.Address("alice"))
	entry := &types.ProxyDelegateEntry{
		Index:            7,
		Address:          proxytest.Address("alice"),
		Handle:           "alice",
		ProofId:          "1790000000000000000",
		RegisteredHeight: 12,
	}
	entryJSON := `{"index":7,"address":"` + address + `","handle":"alice","proof_id":"1790000000000000000","registered_height":12}`
	params := &types.ProxyDelegationParams{MaxDelegates: 2000}

	for _, c := range []struct {
		name   string
		path   string
		method string
		want   proto.Message
		resp   proto.Message
		err    error
		status int
		body   string
	}{
		{"page", "/shielded-vote/v1/delegates?start_after=3&limit=2", "/svote.v1.Query/ProxyDelegates",
			&types.QueryProxyDelegatesRequest{StartAfter: 3, Limit: 2},
			&types.QueryProxyDelegatesResponse{Delegates: []*types.ProxyDelegateEntry{entry}, NextStartAfter: 7}, nil, http.StatusOK,
			`{"delegates":[` + entryJSON + `],"next_start_after":7}`},
		{"default page", "/shielded-vote/v1/delegates", "/svote.v1.Query/ProxyDelegates",
			&types.QueryProxyDelegatesRequest{}, &types.QueryProxyDelegatesResponse{}, nil, http.StatusOK, `{}`},
		{"limit above 1000", "/shielded-vote/v1/delegates?limit=1001", "/svote.v1.Query/ProxyDelegates",
			&types.QueryProxyDelegatesRequest{Limit: 1001}, nil, status.Error(codes.InvalidArgument, "limit must be at most 1000, got 1001"), http.StatusBadRequest, ""},
		{"entry", "/shielded-vote/v1/delegates/7", "/svote.v1.Query/ProxyDelegate",
			&types.QueryProxyDelegateRequest{DelegateIndex: 7}, &types.QueryProxyDelegateResponse{Delegate: entry}, nil, http.StatusOK,
			`{"delegate":` + entryJSON + `}`},
		{"unknown entry", "/shielded-vote/v1/delegates/8", "/svote.v1.Query/ProxyDelegate",
			&types.QueryProxyDelegateRequest{DelegateIndex: 8}, nil, status.Error(codes.NotFound, "delegate 8 not found"), http.StatusNotFound, ""},
		{"by address", "/shielded-vote/v1/delegates/by-address/" + address, "/svote.v1.Query/ProxyDelegateByAddress",
			&types.QueryProxyDelegateByAddressRequest{Address: address}, &types.QueryProxyDelegateByAddressResponse{Delegate: entry}, nil, http.StatusOK,
			`{"delegate":` + entryJSON + `}`},
		{"malformed address", "/shielded-vote/v1/delegates/by-address/sv1x", "/svote.v1.Query/ProxyDelegateByAddress",
			&types.QueryProxyDelegateByAddressRequest{Address: "sv1x"}, nil, status.Error(codes.InvalidArgument, "sv1x is not bech32"), http.StatusBadRequest, ""},
		{"by handle", "/shielded-vote/v1/delegates/by-handle/alice", "/svote.v1.Query/ProxyDelegateByHandle",
			&types.QueryProxyDelegateByHandleRequest{Handle: "alice"}, &types.QueryProxyDelegateByHandleResponse{Delegate: entry}, nil, http.StatusOK,
			`{"delegate":` + entryJSON + `}`},
		{"handle without a live entry", "/shielded-vote/v1/delegates/by-handle/bob", "/svote.v1.Query/ProxyDelegateByHandle",
			&types.QueryProxyDelegateByHandleRequest{Handle: "bob"}, nil, status.Error(codes.NotFound, "no live delegate entry"), http.StatusNotFound, ""},
		{"params", "/shielded-vote/v1/proxy-delegation-params", "/svote.v1.Query/ProxyDelegationParams",
			&types.QueryProxyDelegationParamsRequest{},
			&types.QueryProxyDelegationParamsResponse{Params: params, NextDelegateIndex: 8}, nil, http.StatusOK,
			`{"params":{"max_delegates":2000},"next_delegate_index":8}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			queried := false
			router := proxyRouter("", func(path string, data []byte) (proto.Message, error) {
				queried = true
				require.Equal(t, c.method, path)
				got := c.want.ProtoReflect().New().Interface()
				require.NoError(t, proto.Unmarshal(data, got))
				require.True(t, proto.Equal(c.want, got), "request %v, want %v", got, c.want)
				return c.resp, c.err
			})
			rec := httptest.NewRecorder()
			router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, c.path, nil))
			require.True(t, queried)
			require.Equal(t, c.status, rec.Code, rec.Body.String())
			if c.err != nil {
				require.Contains(t, rec.Body.String(), status.Convert(c.err).Message())
				return
			}
			require.JSONEq(t, c.body, rec.Body.String())
		})
	}
}

// TestProxyQueryRoutesRejectBadParameters checks that malformed path and query
// parameters are a 400 before any query.
func TestProxyQueryRoutesRejectBadParameters(t *testing.T) {
	proxytest.SkipUnlessEnabled(t)
	router := proxyRouter("", func(path string, _ []byte) (proto.Message, error) {
		t.Errorf("a malformed request queried %s", path)
		return nil, status.Error(codes.Internal, "unexpected query")
	})
	for _, path := range []string{
		"/shielded-vote/v1/delegates?start_after=x",
		"/shielded-vote/v1/delegates?limit=4294967296",
		"/shielded-vote/v1/delegates/-1",
		"/shielded-vote/v1/delegates/4294967296",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusBadRequest, rec.Code, "%s: %s", path, rec.Body.String())
	}
}
