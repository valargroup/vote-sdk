package keeper_test

import (
	"google.golang.org/protobuf/proto"

	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// TestRegistryStoreLayout checks each registry value's key and encoding
// (contracts-v1 §3.2).
func (s *ProxyRegistryTestSuite) TestRegistryStoreLayout() {
	kv := s.kv()
	address := proxytest.Address("layout")
	entry := &types.ProxyDelegateEntry{
		Index:            300,
		Address:          address,
		Handle:           "layout",
		ProofId:          "1790000000000000000",
		Status:           types.DelegateStatusSuspended,
		StatusReason:     4,
		RegisteredHeight: 7,
	}
	params := &types.ProxyDelegationParams{ProxyDcPaused: true}
	s.Require().NoError(s.keeper.SetProxyDelegateEntry(kv, entry))
	s.Require().NoError(s.keeper.SetProxyDelegateByAddress(kv, address, 300))
	s.Require().NoError(s.keeper.SetProxyDelegateByHandle(kv, entry.Handle, 300))
	s.Require().NoError(s.keeper.SetProxyNextDelegateIndex(kv, 301))
	s.Require().NoError(s.keeper.SetProxyDelegationParams(kv, params))

	deterministic := func(m proto.Message) []byte {
		bz, err := proto.MarshalOptions{Deterministic: true}.Marshal(m)
		s.Require().NoError(err)
		return bz
	}
	for _, c := range []struct {
		key, value []byte
	}{
		{[]byte{0x1A, 0x01, 0, 0, 0x01, 0x2c}, deterministic(entry)},
		{append([]byte{0x1A, 0x02}, address...), []byte{0, 0, 0x01, 0x2c}},
		{append([]byte{0x1A, 0x03}, "layout"...), []byte{0, 0, 0x01, 0x2c}},
		{[]byte{0x1A, 0x04}, []byte{0, 0, 0x01, 0x2d}},
		{[]byte{0x1A, 0x06}, deterministic(params)},
	} {
		got, err := kv.Get(c.key)
		s.Require().NoError(err)
		s.Require().Equal(c.value, got, "value at %x", c.key)
	}
}
