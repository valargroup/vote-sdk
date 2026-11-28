package keeper_test

import (
	"strings"

	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// TestProxyDelegatesPaging checks ProxyDelegates paging (contracts-v1 §8):
// entries above start_after in ascending order, limit 0 meaning 100 and above
// 1000 InvalidArgument, and next_start_after 0 once nothing remains.
func (s *ProxyRegistryTestSuite) TestProxyDelegatesPaging() {
	s.seedEntries(1, 250)
	page := func(startAfter, limit uint32) ([]uint32, uint32) {
		resp, err := s.queries.ProxyDelegates(s.ctx, &types.QueryProxyDelegatesRequest{StartAfter: startAfter, Limit: limit})
		s.Require().NoError(err)
		var indices []uint32
		for _, entry := range resp.Delegates {
			indices = append(indices, entry.Index)
		}
		return indices, resp.NextStartAfter
	}
	span := func(from, to uint32) []uint32 {
		var indices []uint32
		for index := from; index <= to; index++ {
			indices = append(indices, index)
		}
		return indices
	}
	for _, c := range []struct {
		name              string
		startAfter, limit uint32
		want              []uint32
		wantNext          uint32
	}{
		{"default limit", 0, 0, span(1, 100), 100},
		{"second page", 100, 0, span(101, 200), 200},
		{"last page", 200, 0, span(201, 250), 0},
		{"a page that ends exactly at the last entry", 0, 250, span(1, 250), 0},
		{"past the end", 250, 10, nil, 0},
	} {
		s.Run(c.name, func() {
			got, next := page(c.startAfter, c.limit)
			s.Require().Equal(c.want, got)
			s.Require().Equal(c.wantNext, next)
		})
	}

	_, err := s.queries.ProxyDelegates(s.ctx, &types.QueryProxyDelegatesRequest{Limit: 1001})
	s.Require().Equal(codes.InvalidArgument, status.Code(err), "error: %v", err)
}

// TestProxyDelegateQuery checks ProxyDelegate: the stored entry, or NotFound
// for an unknown index, 0 included (§8).
func (s *ProxyRegistryTestSuite) TestProxyDelegateQuery() {
	s.openRegistry()
	d := s.registerNew("alice", "alice")

	resp, err := s.queries.ProxyDelegate(s.ctx, &types.QueryProxyDelegateRequest{DelegateIndex: d})
	s.Require().NoError(err)
	s.Require().True(proto.Equal(s.entry(d), resp.Delegate))

	for _, index := range []uint32{0, d + 1} {
		_, err := s.queries.ProxyDelegate(s.ctx, &types.QueryProxyDelegateRequest{DelegateIndex: index})
		s.Require().Equal(codes.NotFound, status.Code(err), "index %d: %v", index, err)
	}
}

// TestProxyDelegateByAddressQuery checks ProxyDelegateByAddress (§8): an
// address names its live entry, suspended or not, never a retired one; an
// address without a live entry is NotFound and a malformed one is
// InvalidArgument.
func (s *ProxyRegistryTestSuite) TestProxyDelegateByAddressQuery() {
	s.openRegistry()
	byAddress := func(address string) (*types.ProxyDelegateEntry, codes.Code) {
		resp, err := s.queries.ProxyDelegateByAddress(s.ctx, &types.QueryProxyDelegateByAddressRequest{Address: address})
		return resp.GetDelegate(), status.Code(err)
	}
	alice := proxytest.Bech32(proxytest.Address("alice"))

	first := s.registerNew("alice", "alice")
	got, code := byAddress(alice)
	s.Require().Equal(codes.OK, code)
	s.Require().True(proto.Equal(s.entry(first), got))
	s.setStatus(first, types.DelegateStatusSuspended, 1)
	got, _ = byAddress(alice)
	s.Require().Equal(types.DelegateStatusSuspended, got.GetStatus())

	s.setStatus(first, types.DelegateStatusRetired, 1)
	_, code = byAddress(alice)
	s.Require().Equal(codes.NotFound, code)
	second := s.registerNew("alice", "alice_2")
	got, _ = byAddress(alice)
	s.Require().Equal(second, got.GetIndex())

	for name, c := range map[string]struct {
		address string
		want    codes.Code
	}{
		"an address without an entry": {proxytest.Bech32(proxytest.Address("bob")), codes.NotFound},
		"an uppercase address":        {strings.ToUpper(alice), codes.InvalidArgument},
		"not an address":              {"alice", codes.InvalidArgument},
	} {
		_, code := byAddress(c.address)
		s.Require().Equal(c.want, code, name)
	}
}

// TestProxyDelegateByHandleQuery checks ProxyDelegateByHandle (§8): a handle
// names its live entry, suspended or not, never a retired one; a handle
// without a live entry is NotFound and one that is not canonical is
// InvalidArgument.
func (s *ProxyRegistryTestSuite) TestProxyDelegateByHandleQuery() {
	s.openRegistry()
	byHandle := func(handle string) (*types.ProxyDelegateEntry, codes.Code) {
		resp, err := s.queries.ProxyDelegateByHandle(s.ctx, &types.QueryProxyDelegateByHandleRequest{Handle: handle})
		return resp.GetDelegate(), status.Code(err)
	}

	first := s.registerNew("alice", "alice")
	got, code := byHandle("alice")
	s.Require().Equal(codes.OK, code)
	s.Require().True(proto.Equal(s.entry(first), got))
	s.setStatus(first, types.DelegateStatusSuspended, 1)
	got, _ = byHandle("alice")
	s.Require().Equal(types.DelegateStatusSuspended, got.GetStatus())

	s.setStatus(first, types.DelegateStatusRetired, 1)
	_, code = byHandle("alice")
	s.Require().Equal(codes.NotFound, code)
	second := s.registerNew("alice/2", "alice")
	got, _ = byHandle("alice")
	s.Require().Equal(second, got.GetIndex())

	_, code = byHandle("bob")
	s.Require().Equal(codes.NotFound, code)
	_, code = byHandle("Alice")
	s.Require().Equal(codes.InvalidArgument, code)
}

// TestProxyDelegationParamsQuery checks ProxyDelegationParams: the defaults on
// a store without registry keys (§9), then the stored params and
// next_delegate_index.
func (s *ProxyRegistryTestSuite) TestProxyDelegationParamsQuery() {
	resp, err := s.queries.ProxyDelegationParams(s.ctx, &types.QueryProxyDelegationParamsRequest{})
	s.Require().NoError(err)
	s.Require().True(proto.Equal(&types.ProxyDelegationParams{}, resp.Params), "unset params: %v", resp.Params)
	s.Require().Equal(uint32(1), resp.NextDelegateIndex)
	s.requireNoRegistryKeys()

	s.setParams(500)
	s.registerNew("alice", "alice")
	s.registerNew("bob", "bob")
	params, err := s.keeper.GetProxyDelegationParams(s.kv())
	s.Require().NoError(err)
	params.ProxyDcPaused = true
	s.Require().NoError(s.keeper.SetProxyDelegationParams(s.kv(), params))

	resp, err = s.queries.ProxyDelegationParams(s.ctx, &types.QueryProxyDelegationParamsRequest{})
	s.Require().NoError(err)
	s.Require().True(proto.Equal(params, resp.Params))
	s.Require().Equal(uint32(3), resp.NextDelegateIndex)
}
