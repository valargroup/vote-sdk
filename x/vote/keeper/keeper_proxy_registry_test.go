package keeper_test

import (
	"encoding/binary"
	"math"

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
	params := &types.ProxyDelegationParams{MaxDelegates: 2_000, ProxyDcPaused: true}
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

// TestIterateProxyDelegateEntries checks that entries come in ascending
// index order, strictly after startAfter, and that the callback can stop.
func (s *ProxyRegistryTestSuite) TestIterateProxyDelegateEntries() {
	kv := s.kv()
	for _, index := range []uint32{65_536, 1, 256, 1 << 30, 2, 255} {
		s.Require().NoError(s.keeper.SetProxyDelegateEntry(kv, &types.ProxyDelegateEntry{Index: index}))
	}
	collect := func(startAfter uint32, limit int) []uint32 {
		var got []uint32
		s.Require().NoError(s.keeper.IterateProxyDelegateEntries(kv, startAfter, func(entry *types.ProxyDelegateEntry) bool {
			got = append(got, entry.Index)
			return len(got) == limit
		}))
		return got
	}
	s.Require().Equal([]uint32{1, 2, 255, 256, 65_536, 1 << 30}, collect(0, -1))
	s.Require().Equal([]uint32{255, 256, 65_536, 1 << 30}, collect(2, -1))
	s.Require().Equal([]uint32{256, 65_536}, collect(255, 2))
	s.Require().Empty(collect(1<<30, -1))
	s.Require().Empty(collect(math.MaxUint32, -1))
}

// TestRegistryStoreRejectsCorruptValues checks that an address record or
// next_index value that is not four bytes is an error, not a silent misread.
func (s *ProxyRegistryTestSuite) TestRegistryStoreRejectsCorruptValues() {
	kv := s.kv()
	address := proxytest.Address("corrupt")
	addressKey, err := types.ProxyDelegateAddressKey(address)
	s.Require().NoError(err)
	s.Require().NoError(kv.Set(addressKey, []byte{1, 2, 3}))
	_, _, err = s.keeper.GetProxyDelegateByAddress(kv, address)
	s.Require().ErrorContains(err, "expected 4")

	s.Require().NoError(kv.Set(types.ProxyNextDelegateIndexKey, binary.BigEndian.AppendUint64(nil, 2)))
	_, err = s.keeper.GetProxyNextDelegateIndex(kv)
	s.Require().ErrorContains(err, "expected 4")
}
