package ante_test

import (
	"bytes"
	"time"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

const (
	// proxyAnteChainID is the chain of the proxy ante tests.
	proxyAnteChainID = "zvote-1"
	// proxyAnteTime is the block time of the proxy ante tests.
	proxyAnteTime uint64 = 1_790_000_000
)

// proxyCtx returns the suite's context on chain zvote-1 at proxyAnteTime, in
// FinalizeBlock mode.
func (s *ValidateTestSuite) proxyCtx() sdk.Context {
	return s.ctx.WithChainID(proxyAnteChainID).WithBlockTime(time.Unix(int64(proxyAnteTime), 0).UTC())
}

// setupProxyRegistry stores a registry of two ACTIVE entries, 1 for "alice"
// and 2 for "bob", with their live records and next_index 3.
func (s *ValidateTestSuite) setupProxyRegistry() {
	kv := s.keeper.OpenKVStore(s.ctx)
	for index, handle := range map[uint32]string{1: "alice", 2: "bob"} {
		address := proxytest.Address(handle)
		s.Require().NoError(s.keeper.SetProxyDelegateEntry(kv, &types.ProxyDelegateEntry{
			Index: index, Address: address, Handle: handle, ProofId: "1790000000000000000",
		}))
		s.Require().NoError(s.keeper.SetProxyDelegateByAddress(kv, address, index))
		s.Require().NoError(s.keeper.SetProxyDelegateByHandle(kv, handle, index))
	}
	s.Require().NoError(s.keeper.SetProxyNextDelegateIndex(kv, 3))
}

// proxyAnteRound is the round of the batch, reveal and tree capacity ante
// tests.
var proxyAnteRound = bytes.Repeat([]byte{0xC1}, 32)

// setupProxyRound stores proxyAnteRound, changed by mutate: an ACTIVE proxy
// round created an hour before proxyAnteTime and ending a day after it, with
// two proposals of two options.
func (s *ValidateTestSuite) setupProxyRound(mutate func(*types.VoteRound)) {
	round := proxytest.Round(proxyAnteRound, 2, 2)
	round.CreatedAtTime = proxyAnteTime - 3600
	round.VoteEndTime = proxyAnteTime + 86_400
	round.ProxyDelegation.NextDelegateIndexAtCreation = 3
	mutate(round)
	s.Require().NoError(s.keeper.SetVoteRound(s.keeper.OpenKVStore(s.ctx), round))
}
