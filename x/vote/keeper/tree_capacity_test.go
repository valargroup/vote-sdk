package keeper_test

import (
	errorsmod "cosmossdk.io/errors"

	svtest "github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/keeper"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// These tests hold every append to a round's depth-24 tree to leaf index
// types.ProxyMaxTreePosition once proxy delegation is enabled
// (docs/proxy-delegation/contracts-v1.md §5.1).

// deliver runs msg through the handler for its tag.
func (s *ProxyBatchTestSuite) deliver(msg types.VoteMessage) error {
	h := s.msgServer
	var err error
	switch m := msg.(type) {
	case *types.MsgDelegateVote:
		_, err = h.DelegateVote(s.ctx, m)
	case *types.MsgCastVote:
		_, err = h.CastVote(s.ctx, m)
	case *types.MsgCastVoteBatch:
		_, err = h.CastVoteBatch(s.ctx, m)
	case *types.MsgDelegateAndCastVoteBatch:
		_, err = h.DelegateAndCastVoteBatch(s.ctx, m)
	case *types.MsgProxyDelegationBatch:
		_, err = h.ProxyDelegationBatch(s.ctx, m)
	default:
		s.FailNow("no handler", "%T", msg)
	}
	return err
}

// seedTree sets proxyBatchRound's tree size to next without storing leaves.
func (s *ProxyBatchTestSuite) seedTree(next uint64) {
	s.Require().NoError(s.keeper.SetCommitmentTreeState(s.kv(), proxyBatchRound, &types.CommitmentTreeState{NextIndex: next}))
}

// requireTreeFull fails unless err is ErrCommitmentTreeFull with its
// registered code 11 in codespace vote.
func (s *ProxyBatchTestSuite) requireTreeFull(err error, tag string) {
	s.Require().ErrorIs(err, types.ErrCommitmentTreeFull, tag)
	codespace, code, _ := errorsmod.ABCIInfo(err, false)
	s.Require().Equal(types.ModuleName, codespace, tag)
	s.Require().Equal(uint32(11), code, tag)
}

// TestTreeCapacityExactFit checks each appending tag at the tree's last
// slots: with one slot too few it is refused with code 11 before any write,
// and when its last leaf lands at ProxyMaxTreePosition it succeeds, having
// appended exactly CommitmentAppendCount leaves.
func (s *ProxyBatchTestSuite) TestTreeCapacityExactFit() {
	txs := append(svtest.AppendingTxs(proxyBatchRound, proxyBatchAnchor), svtest.AppendingTx{Tag: "0x09", Msg: proxyBatch(3, false), Appends: 4})
	for _, tx := range txs {
		s.Run(tx.Tag, func() {
			s.SetupTest()
			s.Require().Equal(tx.Appends, keeper.CommitmentAppendCount(tx.Msg))

			s.seedTree(types.ProxyMaxTreePosition + 2 - tx.Appends)
			before := s.state()
			s.requireTreeFull(s.deliver(tx.Msg), tx.Tag)
			s.Require().Equal(before, s.state())

			s.seedTree(types.ProxyMaxTreePosition + 1 - tx.Appends)
			s.Require().NoError(s.deliver(tx.Msg))
			after := s.state()
			s.Require().Equal(types.ProxyMaxTreePosition+1, after.treeSize)
			s.Require().Len(after.leaves, int(tx.Appends))
		})
	}
}
