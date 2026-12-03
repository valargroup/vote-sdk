package keeper_test

import (
	"bytes"
	"crypto/rand"

	"github.com/valargroup/vote-sdk/crypto/p521"
	svtest "github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// registerP521Validators registers a Pallas and a P-521 key for n validators
// and makes them bonded. It returns their valoper addresses.
func (s *MsgServerTestSuite) registerP521Validators(n int) []string {
	addrs, _ := s.registerValidators(n)
	for i := range addrs {
		sk, err := p521.RandomScalar(rand.Reader)
		s.Require().NoError(err)
		pk, err := new(p521.Point).ScalarBaseMult(sk).Bytes()
		s.Require().NoError(err)
		_, err = s.msgServer.RegisterP521Key(s.ctx, &types.MsgRegisterP521Key{
			Creator: testAccAddr(byte(i + 1)),
			P521Pk:  pk,
		})
		s.Require().NoError(err)
	}
	s.setupWithMockStaking(addrs...)
	return addrs
}

func (s *MsgServerTestSuite) setActivationHeight(h uint64) {
	s.Require().NoError(s.keeper.SetSuite1ActivationHeight(s.keeper.OpenKVStore(s.ctx), h))
}

// TestSuite1_CreationCutover checks that the suite is decided when a
// creation executes: a suite 0 creation proposed before the activation height
// but approved after it fails, and suite 1 is rejected before activation.
func (s *MsgServerTestSuite) TestSuite1_CreationCutover() {
	s.SetupTest()
	s.registerP521Validators(1)
	manager1, manager2 := testAccAddr(0x41), testAccAddr(0x42)
	kv := s.keeper.OpenKVStore(s.ctx)
	s.Require().NoError(s.keeper.SetVoteManagers(kv, &types.VoteManagerSet{
		Addresses: []string{manager1, manager2},
		Threshold: 2,
	}))

	suite0 := validSetupMsg()
	suite0.Creator = manager1
	queued, err := s.proposeCoordinatorAction(s.ctx, manager1, suite0)
	s.Require().NoError(err)
	s.Require().False(queued.Executed)

	suite1 := validSetupMsg()
	suite1.Creator = manager1
	suite1.CryptoSuite = types.CryptoSuiteP521
	suite1.Title = "suite 1"
	early, err := s.proposeCoordinatorAction(s.ctx, manager1, suite1)
	s.Require().NoError(err)
	_, err = s.msgServer.ApproveCoordinatorAction(s.ctx, &types.MsgApproveCoordinatorAction{Creator: manager2, ActionId: early.ActionId})
	s.Require().ErrorIs(err, types.ErrCryptoSuiteMismatch, "suite 1 needs activation")

	s.ctx = s.ctx.WithBlockHeight(100)
	s.setActivationHeight(100)
	_, err = s.msgServer.ApproveCoordinatorAction(s.ctx, &types.MsgApproveCoordinatorAction{Creator: manager2, ActionId: queued.ActionId})
	s.Require().ErrorIs(err, types.ErrCryptoSuiteMismatch, "a queued suite 0 creation must not execute after activation")

	resp, err := s.msgServer.ApproveCoordinatorAction(s.ctx, &types.MsgApproveCoordinatorAction{Creator: manager2, ActionId: early.ActionId})
	s.Require().NoError(err)
	s.Require().True(resp.Executed)
	round, err := s.keeper.GetVoteRound(kv, computeExpectedRoundID(suite1, 100))
	s.Require().NoError(err)
	s.Require().Equal(types.CryptoSuiteP521, round.CryptoSuite)
	s.Require().Len(round.CeremonyValidators, 1)
	s.Require().Len(round.CeremonyValidators[0].P521Pk, p521.PointSize)
	s.Require().Empty(round.CeremonyValidators[0].PallasPk)

	unknown := validSetupMsg()
	unknown.Creator = manager1
	unknown.CryptoSuite = 2
	_, err = s.proposeCoordinatorAction(s.ctx, manager1, unknown)
	s.Require().ErrorIs(err, types.ErrInvalidField)
}

// activeSuite1Round stores an ACTIVE suite 1 round whose key comes from a
// (t, n) sharing, and returns the shares.
func (s *MsgServerTestSuite) activeSuite1Round(roundID []byte, t, n int) (*types.VoteRound, []p521.Share, *p521.Point) {
	secret, err := p521.RandomScalar(rand.Reader)
	s.Require().NoError(err)
	shares, coeffs, err := p521.Split(secret, t, n)
	s.Require().NoError(err)
	round := svtest.ActiveRoundFixture(roundID)
	round.CryptoSuite = types.CryptoSuiteP521
	round.Threshold = uint32(t)
	for j, c := range p521.FeldmanCommit(coeffs) {
		b, err := c.Bytes()
		s.Require().NoError(err)
		round.FeldmanCommitments = append(round.FeldmanCommitments, b)
		if j == 0 {
			round.EaPk = b
		}
	}
	for i := 0; i < n; i++ {
		round.CeremonyValidators = append(round.CeremonyValidators, &types.ValidatorPallasKey{
			ValidatorAddress: testValoperAddr(byte(i + 1)), ShamirIndex: uint32(i + 1),
		})
	}
	s.Require().NoError(s.keeper.SetVoteRound(s.keeper.OpenKVStore(s.ctx), round))
	pk, err := new(p521.Point).SetBytes(round.EaPk)
	s.Require().NoError(err)
	return round, shares, pk
}

// suite1Reveal returns a suite 1 reveal of ct for proposal 1 and decision.
func suite1Reveal(roundID []byte, seed byte, decision uint32, ct *p521.Ciphertext) *types.MsgRevealShare {
	return &types.MsgRevealShare{
		ShareNullifier:           svtest.MakeNullifier(seed),
		P521Ciphertext:           p521.MarshalAccumulator(ct),
		ShareCommitment:          bytes.Repeat([]byte{0x07}, 32),
		BridgeProof:              make([]byte, types.BridgeProofSize),
		ProposalId:               1,
		VoteDecision:             decision,
		Proof:                    []byte("mock-reveal-share-proof"),
		VoteRoundId:              roundID,
		VoteCommTreeAnchorHeight: 10,
	}
}

// encryptWith encrypts v under pk with randomness r.
func encryptWith(pk *p521.Point, v uint64, r *p521.Scalar) *p521.Ciphertext {
	rY := new(p521.Point).ScalarMult(r, pk)
	return &p521.Ciphertext{A: new(p521.Point).ScalarBaseMult(r), B: rY.Add(p521.ValuePoint(v), rY)}
}

// TestSuite1_GenesisRoundTripMixedSuites exports a chain with a suite 0 and
// a suite 1 round, including an identity accumulator half and identity
// partials, then imports it into a fresh keeper and exports it again.
func (s *MsgServerTestSuite) TestSuite1_GenesisRoundTripMixedSuites() {
	s.SetupTest()
	s.seedVoteManagers(testAccAddr(0x61))
	s.registerP521Validators(1)
	s.setActivationHeight(77)

	suite0ID := bytes.Repeat([]byte{0x53}, 32)
	s.setupActiveRound(suite0ID)
	s.Require().NoError(s.keeper.AddToTally(s.keeper.OpenKVStore(s.ctx), suite0ID, 1, 1, validCiphertextBytes(s.T(), 4)))

	suite1ID := bytes.Repeat([]byte{0x54}, 32)
	_, _, pk := s.activeSuite1Round(suite1ID, 1, 1)
	r1, err := p521.RandomScalar(rand.Reader)
	s.Require().NoError(err)
	r2 := new(p521.Scalar).Sub(p521.NewScalar(), r1)
	for i, ct := range []*p521.Ciphertext{encryptWith(pk, 2, r1), encryptWith(pk, 1, r2)} {
		_, err := s.msgServer.RevealShare(s.ctx, suite1Reveal(suite1ID, byte(i+1), 1, ct))
		s.Require().NoError(err)
	}
	s.Require().NoError(s.keeper.SetPartialDecryptions(s.keeper.OpenKVStore(s.ctx), suite1ID, 1, []*types.PartialDecryptionEntry{{
		ProposalId: 1, VoteDecision: 1, PartialDecrypt: make([]byte, p521.PointSize),
	}}))

	exported, err := s.keeper.ExportGenesis(s.keeper.OpenKVStore(s.ctx))
	s.Require().NoError(err)
	s.Require().NoError(types.ValidateGenesisState(exported))
	s.Require().Len(exported.P521Keys, 1)
	s.Require().EqualValues(77, exported.Suite1ActivationHeight)

	s.SetupTest()
	s.Require().NoError(s.keeper.InitGenesis(s.keeper.OpenKVStore(s.ctx), exported))
	again, err := s.keeper.ExportGenesis(s.keeper.OpenKVStore(s.ctx))
	s.Require().NoError(err)
	s.Require().Equal(exported.String(), again.String())

	// A suite 1 accumulator of Pallas length does not validate.
	for _, acc := range exported.TallyAccumulators {
		if bytes.Equal(acc.RoundId, suite1ID) {
			acc.Ciphertext = acc.Ciphertext[:64]
		}
	}
	s.Require().Error(types.ValidateGenesisState(exported))
}
