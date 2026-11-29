package ante_test

import (
	"github.com/valargroup/vote-sdk/ffi/redpallas"
	"github.com/valargroup/vote-sdk/ffi/zkp"
	svtest "github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/ante"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// These tests check the ante's tree capacity step: once proxy delegation is
// enabled, 0x02, 0x03, 0x06 and 0x07 need room for every leaf they append in
// CheckTx, RecheckTx and FinalizeBlock, as 0x09 does, so an overfull tx
// never reaches EndBlock (docs/proxy-delegation/contracts-v1.md §5.1).

// mockProxyOpts returns m's options with mock verifiers.
func mockProxyOpts(m proxyMode) ante.ValidateOpts {
	return proxyOpts(m, redpallas.NewMockVerifier(), zkp.NewMockVerifier())
}

// TestTreeCapacityAnteExactFit checks each tag at the tree's last slots
// with the gate open: a tx whose last leaf lands at ProxyMaxTreePosition
// passes in every mode, and with one slot fewer it is code 11.
func (s *ValidateTestSuite) TestTreeCapacityAnteExactFit() {
	proxytest.SkipUnlessEnabled(s.T())
	for _, tx := range svtest.AppendingTxs(proxyAnteRound, proxyBatchAnteAnchor) {
		s.Run(tx.Tag, func() {
			s.SetupTest()
			s.setupProxyBatchRound(func(*types.VoteRound) {})
			for _, m := range s.proxyModes() {
				storeSetter{s}.fillTree(tx.Appends)
				s.Require().NoError(ante.ValidateVoteTx(m.ctx, tx.Msg, s.keeper, mockProxyOpts(m)), m.name)
				storeSetter{s}.fillTree(tx.Appends - 1)
				s.requireVoteCode(ante.ValidateVoteTx(m.ctx, tx.Msg, s.keeper, mockProxyOpts(m)), types.ErrCommitmentTreeFull)
			}
		})
	}
}

// TestTreeCapacityAnteAfterNullifiers checks that the capacity step follows
// the nullifier check, as in 0x09, so a landed tx's retry on a full tree is
// still code 2.
func (s *ValidateTestSuite) TestTreeCapacityAnteAfterNullifiers() {
	proxytest.SkipUnlessEnabled(s.T())
	for _, tx := range svtest.AppendingTxs(proxyAnteRound, proxyBatchAnteAnchor) {
		s.Run(tx.Tag, func() {
			s.SetupTest()
			s.setupProxyBatchRound(func(*types.VoteRound) {})
			storeSetter{s}.fillTree(0)
			s.recordNullifier(tx.NfType, proxyAnteRound, tx.Nullifier)
			for _, m := range s.proxyModes() {
				s.requireVoteCode(ante.ValidateVoteTx(m.ctx, tx.Msg, s.keeper, mockProxyOpts(m)), types.ErrDuplicateNullifier)
			}
		})
	}
}
