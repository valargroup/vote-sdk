package ante_test

import (
	"bytes"
	"fmt"

	"github.com/valargroup/vote-sdk/crypto/p521"
	"github.com/valargroup/vote-sdk/ffi/redpallas"
	"github.com/valargroup/vote-sdk/ffi/zkp"
	"github.com/valargroup/vote-sdk/x/vote/ante"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// suite1Verifier records which suite's verifiers ran and can fail the bridge.
type suite1Verifier struct {
	zkp.MockVerifier
	calls     []string
	bridgeErr error
	roundKey  []byte
}

func (v *suite1Verifier) VerifyVoteCommitment(_ []byte, _ zkp.VoteCommitmentInputs) error {
	v.calls = append(v.calls, "zkp2")
	return nil
}

func (v *suite1Verifier) VerifyVoteCommitmentSuite1(_ []byte, _ zkp.VoteCommitmentInputs) error {
	v.calls = append(v.calls, "zkp2'")
	return nil
}

func (v *suite1Verifier) VerifyVoteShareSuite1(_ []byte, _ zkp.Suite1RevealInputs) error {
	v.calls = append(v.calls, "zkp3'")
	return nil
}

func (v *suite1Verifier) VerifyBridge(_ []byte, inputs zkp.Suite1RevealInputs) error {
	v.calls = append(v.calls, "bridge")
	v.roundKey = inputs.RoundKey
	return v.bridgeErr
}

// setupSuite1Round turns the active test round into a suite 1 round whose
// ea_pk is G'.
func (s *ValidateTestSuite) setupSuite1Round() []byte {
	s.setupActiveRound()
	kv := s.keeper.OpenKVStore(s.ctx)
	round, err := s.keeper.GetVoteRound(kv, testRoundID)
	s.Require().NoError(err)
	round.CryptoSuite = types.CryptoSuiteP521
	round.EaPk, err = p521.NewGeneratorPoint().Bytes()
	s.Require().NoError(err)
	s.Require().NoError(s.keeper.SetVoteRound(kv, round))
	return round.EaPk
}

func newSuite1Reveal() *types.MsgRevealShare {
	msg := newValidMsgRevealShare()
	msg.EncShare = nil
	msg.P521Ciphertext = bytes.Repeat([]byte{0x03}, types.P521CiphertextSize)
	msg.ShareCommitment = bytes.Repeat([]byte{0x07}, types.ShareCommitmentSize)
	msg.BridgeProof = bytes.Repeat([]byte{0x09}, types.BridgeProofSize)
	return msg
}

// TestSuite1Reveal checks that a reveal must match its round's suite, that
// suite 1 reveals run the bridge under the round's ea_pk and then ZKP3',
// and that a bridge rejection rejects the reveal.
func (s *ValidateTestSuite) TestSuite1Reveal() {
	s.SetupTest()
	eaPk := s.setupSuite1Round()

	v := &suite1Verifier{}
	opts := ante.ValidateOpts{SigVerifier: redpallas.NewMockVerifier(), ZKPVerifier: v}
	s.Require().NoError(ante.ValidateVoteTx(s.ctx, newSuite1Reveal(), s.keeper, opts))
	s.Require().Equal([]string{"bridge", "zkp3'"}, v.calls)
	s.Require().Equal(eaPk, v.roundKey)

	v.bridgeErr = fmt.Errorf("challenge mismatch")
	err := ante.ValidateVoteTx(s.ctx, newSuite1Reveal(), s.keeper, opts)
	s.Require().ErrorIs(err, types.ErrInvalidProof)
	s.Require().ErrorContains(err, "bridge")

	err = ante.ValidateVoteTx(s.ctx, newValidMsgRevealShare(), s.keeper, mockOpts())
	s.Require().ErrorIs(err, types.ErrCryptoSuiteMismatch)

	s.SetupTest()
	s.setupActiveRound()
	err = ante.ValidateVoteTx(s.ctx, newSuite1Reveal(), s.keeper, mockOpts())
	s.Require().ErrorIs(err, types.ErrCryptoSuiteMismatch)
}

// TestSuite1Cast checks that suite 1 casts need the round's ea_pk_digest and
// verify with ZKP2', in the single, batch and combined formats, and that
// suite 0 casts carry no digest.
func (s *ValidateTestSuite) TestSuite1Cast() {
	s.SetupTest()
	eaPk := s.setupSuite1Round()
	digest := types.EaPkDigest(eaPk)

	single := newValidMsgCastVote()
	single.EaPkDigest = digest
	batch := newValidMsgCastVoteBatch()
	combined := newValidMsgDelegateAndCastVoteBatch()
	for _, vote := range append(batch.Votes, combined.Batch.Votes...) {
		vote.EaPkDigest = digest
	}
	for _, msg := range []types.VoteMessage{single, batch, combined} {
		v := &suite1Verifier{}
		opts := ante.ValidateOpts{SigVerifier: redpallas.NewMockVerifier(), ZKPVerifier: v}
		s.Require().NoError(ante.ValidateVoteTx(s.ctx, msg, s.keeper, opts), "%T", msg)
		s.Require().NotContains(v.calls, "zkp2")
		s.Require().Contains(v.calls, "zkp2'")
	}

	single.EaPkDigest = bytes.Repeat([]byte{0x01}, types.EaPkDigestSize)
	s.Require().ErrorIs(ante.ValidateVoteTx(s.ctx, single, s.keeper, mockOpts()), types.ErrCryptoSuiteMismatch)
	single.EaPkDigest = nil
	s.Require().ErrorIs(ante.ValidateVoteTx(s.ctx, single, s.keeper, mockOpts()), types.ErrCryptoSuiteMismatch)

	s.setupActiveRound()
	single.EaPkDigest = digest
	s.Require().ErrorIs(ante.ValidateVoteTx(s.ctx, single, s.keeper, mockOpts()), types.ErrCryptoSuiteMismatch)
}
