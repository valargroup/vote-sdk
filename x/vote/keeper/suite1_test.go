package keeper_test

import (
	"bytes"
	"crypto/rand"

	"google.golang.org/protobuf/proto"

	"github.com/valargroup/vote-sdk/crypto/p521"
	svtest "github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/keeper"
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

// suite1Deal is one dealer's contribution and its secret.
type suite1Deal struct {
	msg    *types.MsgContributeDKG
	secret *p521.Scalar
}

// dealSuite1 builds a valid suite 1 contribution from dealer to every other
// ceremony validator of round.
func (s *MsgServerTestSuite) dealSuite1(round *types.VoteRound, dealer string, t int) suite1Deal {
	secret, err := p521.RandomScalar(rand.Reader)
	s.Require().NoError(err)
	shares, coeffs, err := p521.Split(secret, t, len(round.CeremonyValidators))
	s.Require().NoError(err)
	var commitments [][]byte
	for _, c := range p521.FeldmanCommit(coeffs) {
		b, err := c.Bytes()
		s.Require().NoError(err)
		commitments = append(commitments, b)
	}
	proof, err := p521.GenerateConstantTermProof(secret, s.ctx.ChainID(), round.VoteRoundId, dealer, commitments)
	s.Require().NoError(err)
	var payloads []*types.DealerPayload
	for i, v := range round.CeremonyValidators {
		if v.ValidatorAddress == dealer {
			continue
		}
		pk, err := new(p521.Point).SetBytes(v.P521Pk)
		s.Require().NoError(err)
		enc, ct, err := p521.SealDeal(pk, p521.DealContext{
			ChainID: s.ctx.ChainID(), RoundID: round.VoteRoundId, Dealer: dealer, Recipient: v.ValidatorAddress,
		}, shares[i].Value, rand.Reader)
		s.Require().NoError(err)
		payloads = append(payloads, &types.DealerPayload{ValidatorAddress: v.ValidatorAddress, EphemeralPk: enc, Ciphertext: ct})
	}
	return suite1Deal{
		msg: &types.MsgContributeDKG{
			Creator: dealer, VoteRoundId: round.VoteRoundId,
			FeldmanCommitments: commitments, Payloads: payloads, ConstantTermProof: proof,
		},
		secret: secret,
	}
}

// pendingSuite1Round stores a REGISTERING suite 1 round over the validators.
func (s *MsgServerTestSuite) pendingSuite1Round(addrs []string) *types.VoteRound {
	kv := s.keeper.OpenKVStore(s.ctx)
	var validators []*types.ValidatorPallasKey
	for _, addr := range addrs {
		key, err := s.keeper.GetP521Key(kv, addr)
		s.Require().NoError(err)
		validators = append(validators, &types.ValidatorPallasKey{ValidatorAddress: addr, P521Pk: key.P521Pk})
	}
	roundID := s.createPendingRound(validators)
	round, err := s.keeper.GetVoteRound(kv, roundID)
	s.Require().NoError(err)
	round.CryptoSuite = types.CryptoSuiteP521
	s.Require().NoError(s.keeper.SetVoteRound(kv, round))
	return round
}

// TestSuite1_DKGOnP521 runs a three-validator suite 1 DKG through
// ContributeDKG: deals travel over HPKE, and the round key is the P-521 sum
// of the dealers' secrets.
func (s *MsgServerTestSuite) TestSuite1_DKGOnP521() {
	s.SetupTest()
	addrs := s.registerP521Validators(3)
	round := s.pendingSuite1Round(addrs)
	t, err := keeper.ThresholdForN(3)
	s.Require().NoError(err)

	deals := make([]suite1Deal, len(addrs))
	for i, addr := range addrs {
		deals[i] = s.dealSuite1(round, addr, t)
	}

	// A Pallas-sized deal is rejected in a suite 1 round.
	bad := proto.Clone(deals[0].msg).(*types.MsgContributeDKG)
	bad.Payloads[0] = &types.DealerPayload{ValidatorAddress: addrs[1], EphemeralPk: make([]byte, 32), Ciphertext: make([]byte, 48)}
	s.setBlockProposer(addrs[0])
	_, err = s.msgServer.ContributeDKG(s.ctx, bad)
	s.Require().ErrorIs(err, types.ErrPayloadMismatch)

	secret := p521.NewScalar()
	for i, addr := range addrs {
		s.setBlockProposer(addr)
		_, err := s.msgServer.ContributeDKG(s.ctx, deals[i].msg)
		s.Require().NoError(err)
		secret.Add(secret, deals[i].secret)
	}

	round, err = s.keeper.GetVoteRound(s.keeper.OpenKVStore(s.ctx), round.VoteRoundId)
	s.Require().NoError(err)
	s.Require().Equal(types.CeremonyStatus_CEREMONY_STATUS_DEALT, round.CeremonyStatus)
	s.Require().EqualValues(t, round.Threshold)
	eaPk, err := new(p521.Point).ScalarBaseMult(secret).Bytes()
	s.Require().NoError(err)
	s.Require().Equal(eaPk, round.EaPk)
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

// TestSuite1_RevealTallyLifecycle reveals suite 1 shares on two
// accumulators of proposal 1. Decision 1 gets two shares whose A halves
// cancel (r2 = n - r1), so its partials are identities with no proof;
// decision 0 gets ordinary shares with DLEQ-proven partials. t validators
// submit partials and SubmitTally finalizes. A wrong total and a wrong-suite
// reveal are rejected.
func (s *MsgServerTestSuite) TestSuite1_RevealTallyLifecycle() {
	s.SetupTest()
	roundID := bytes.Repeat([]byte{0x51}, 32)
	round, shares, pk := s.activeSuite1Round(roundID, 2, 3)
	kv := s.keeper.OpenKVStore(s.ctx)

	// A suite 0 reveal does not fit a suite 1 round.
	_, err := s.msgServer.RevealShare(s.ctx, svtest.ValidRevealShare(roundID, 10, 9))
	s.Require().ErrorIs(err, types.ErrCryptoSuiteMismatch)

	r1, err := p521.RandomScalar(rand.Reader)
	s.Require().NoError(err)
	r2 := new(p521.Scalar).Sub(p521.NewScalar(), r1)
	other, err := p521.RandomScalar(rand.Reader)
	s.Require().NoError(err)
	reveals := []*types.MsgRevealShare{
		suite1Reveal(roundID, 1, 1, encryptWith(pk, 5, r1)),
		suite1Reveal(roundID, 2, 1, encryptWith(pk, 0, r2)),
		suite1Reveal(roundID, 3, 0, encryptWith(pk, 7, other)),
		suite1Reveal(roundID, 4, 0, encryptWith(pk, 4, r1)),
	}
	for _, msg := range reveals {
		_, err := s.msgServer.RevealShare(s.ctx, msg)
		s.Require().NoError(err)
	}
	acc, err := s.keeper.GetTally(kv, roundID, 1, 1)
	s.Require().NoError(err)
	s.Require().Equal(make([]byte, p521.PointSize), acc[:p521.PointSize], "a cancelled A is stored as the sentinel")

	s.tallySuite1(round, shares, map[uint32]uint64{0: 11, 1: 5})
}

// tallySuite1 moves round to TALLYING, submits partial decryptions of every
// proposal 1 accumulator from the first t validators, and checks SubmitTally
// against the wanted totals by decision. A partial whose DLEQ proof was made
// with another validator's share is rejected.
func (s *MsgServerTestSuite) tallySuite1(round *types.VoteRound, shares []p521.Share, want map[uint32]uint64) {
	kv := s.keeper.OpenKVStore(s.ctx)
	round.Status = types.SessionStatus_SESSION_STATUS_TALLYING
	s.Require().NoError(s.keeper.SetVoteRound(kv, round))
	accs, err := s.keeper.LoadSuite1Accumulators(kv, round)
	s.Require().NoError(err)
	s.Require().Len(accs, len(want))

	for i := 0; i < int(round.Threshold); i++ {
		addr := round.CeremonyValidators[i].ValidatorAddress
		s.setBlockProposer(addr)
		submit := func(proofShare *p521.Scalar) error {
			var entries []*types.PartialDecryptionEntry
			for _, acc := range accs {
				entry := &types.PartialDecryptionEntry{
					ProposalId: acc.ProposalID, VoteDecision: acc.VoteDecision,
					PartialDecrypt: p521.MarshalStatePoint(p521.PartialDecrypt(shares[i].Value, acc.Ciphertext.A)),
				}
				if !acc.Ciphertext.A.IsIdentity() {
					entry.DleqProof, err = p521.GeneratePartialDecryptDLEQ(proofShare, acc.Ciphertext.A)
					s.Require().NoError(err)
				}
				entries = append(entries, entry)
			}
			_, err := s.msgServer.SubmitPartialDecryption(s.ctx, &types.MsgSubmitPartialDecryption{
				VoteRoundId: round.VoteRoundId, Creator: addr, ValidatorIndex: uint32(i + 1), Entries: entries,
			})
			return err
		}
		if i == 0 {
			s.Require().ErrorContains(submit(shares[1].Value), "DLEQ")
		}
		s.Require().NoError(submit(shares[i].Value))
	}

	creator := round.CeremonyValidators[0].ValidatorAddress
	s.setBlockProposer(creator)
	tally := func(delta uint64) error {
		var entries []*types.TallyEntry
		for decision, total := range want {
			entries = append(entries, &types.TallyEntry{ProposalId: 1, VoteDecision: decision, TotalValue: total + delta})
		}
		_, err := s.msgServer.SubmitTally(s.ctx, svtest.ValidSubmitTallyWithEntries(round.VoteRoundId, creator, entries))
		return err
	}
	s.Require().ErrorIs(tally(1), types.ErrTallyMismatch)
	s.Require().NoError(tally(0))
	final, err := s.keeper.GetVoteRound(kv, round.VoteRoundId)
	s.Require().NoError(err)
	s.Require().Equal(types.SessionStatus_SESSION_STATUS_FINALIZED, final.Status)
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
