package types_test

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/blake2b"

	svtest "github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// TestEaPkDigestMatchesRust checks the Go digest against the value the Rust
// suite 1 code wrote into the shared fixture.
func TestEaPkDigestMatchesRust(t *testing.T) {
	raw, err := os.ReadFile("../../../ffi/zkp/testdata/suite1_vote.json")
	require.NoError(t, err)
	var f struct {
		RoundKey   string `json:"round_key"`
		EaPkDigest string `json:"ea_pk_digest"`
	}
	require.NoError(t, json.Unmarshal(raw, &f))
	key, err := hex.DecodeString(f.RoundKey)
	require.NoError(t, err)
	require.Equal(t, f.EaPkDigest, hex.EncodeToString(types.EaPkDigest(key)))
}

// suite1RevealMsg returns a well-formed suite 1 reveal.
func suite1RevealMsg() *types.MsgRevealShare {
	msg := svtest.ValidRevealShare(bytes.Repeat([]byte{0x01}, 32), 10, 1)
	msg.EncShare = nil
	msg.P521Ciphertext = make([]byte, types.P521CiphertextSize)
	msg.ShareCommitment = make([]byte, types.ShareCommitmentSize)
	msg.BridgeProof = make([]byte, types.BridgeProofSize)
	return msg
}

// TestRevealShareShape checks that a reveal carries exactly one suite's
// fields with their exact sizes.
func TestRevealShareShape(t *testing.T) {
	require.NoError(t, svtest.ValidRevealShare(bytes.Repeat([]byte{0x01}, 32), 10, 1).ValidateBasic())
	require.NoError(t, suite1RevealMsg().ValidateBasic())
	require.Equal(t, types.CryptoSuiteP521, suite1RevealMsg().CryptoSuite())

	for name, mutate := range map[string]func(*types.MsgRevealShare){
		"suite 1 with enc_share":     func(m *types.MsgRevealShare) { m.EncShare = make([]byte, 64) },
		"short ciphertext":           func(m *types.MsgRevealShare) { m.P521Ciphertext = m.P521Ciphertext[:133] },
		"missing share commitment":   func(m *types.MsgRevealShare) { m.ShareCommitment = nil },
		"long bridge proof":          func(m *types.MsgRevealShare) { m.BridgeProof = make([]byte, 145) },
		"suite 0 with bridge fields": func(m *types.MsgRevealShare) { m.P521Ciphertext = nil; m.EncShare = make([]byte, 64) },
	} {
		msg := suite1RevealMsg()
		mutate(msg)
		require.ErrorIs(t, msg.ValidateBasic(), types.ErrInvalidField, name)
	}
}

// TestCastSighashBindsEaPkDigest checks that suite 0 sighashes are unchanged
// by the new field and that suite 1 sighashes bind the digest, in all three
// cast formats. A batch may not mix suites.
func TestCastSighashBindsEaPkDigest(t *testing.T) {
	roundID := bytes.Repeat([]byte{0x01}, 32)
	vote := svtest.ValidCastVote(roundID, 10, 1)
	legacy := types.ComputeCastVoteSighash(vote)
	batch := &types.MsgCastVoteBatch{Votes: []*types.MsgCastVote{vote}}
	legacyBatch := types.ComputeCastVoteBatchSighash(batch)
	combined := &types.MsgDelegateAndCastVoteBatch{Delegation: svtest.ValidDelegation(roundID, 1), Batch: batch}
	legacyCombined := types.ComputeDelegateAndCastVoteBatchSighash(combined)

	vote.EaPkDigest = bytes.Repeat([]byte{0xD1}, types.EaPkDigestSize)
	require.NoError(t, vote.ValidateBasic())
	digest1 := types.ComputeCastVoteSighash(vote)
	batch1 := types.ComputeCastVoteBatchSighash(batch)
	combined1 := types.ComputeDelegateAndCastVoteBatchSighash(combined)
	require.NotEqual(t, legacy, digest1)
	require.NotEqual(t, legacyBatch, batch1)
	require.NotEqual(t, legacyCombined, combined1)

	vote.EaPkDigest = bytes.Repeat([]byte{0xD2}, types.EaPkDigestSize)
	require.NotEqual(t, digest1, types.ComputeCastVoteSighash(vote))
	require.NotEqual(t, batch1, types.ComputeCastVoteBatchSighash(batch))
	require.NotEqual(t, combined1, types.ComputeDelegateAndCastVoteBatchSighash(combined))

	vote.EaPkDigest = vote.EaPkDigest[:31]
	require.ErrorIs(t, vote.ValidateBasic(), types.ErrInvalidField)

	vote.EaPkDigest = bytes.Repeat([]byte{0xD1}, types.EaPkDigestSize)
	batch.Votes = append(batch.Votes, svtest.ValidCastVote(roundID, 10, 2))
	batch.Votes[1].ProposalId = 2
	require.ErrorContains(t, batch.ValidateBasic(), "mixes casts")
}

// TestCastSighashSuite1Layout pins where the digest goes in the single-cast
// preimage: right after vote_comm_tree_anchor_height (the contract with the
// wallet library).
func TestCastSighashSuite1Layout(t *testing.T) {
	vote := svtest.ValidCastVote(bytes.Repeat([]byte{0x01}, 32), 10, 1)
	vote.EaPkDigest = bytes.Repeat([]byte{0xD1}, types.EaPkDigestSize)
	pad := func(b []byte) []byte { return append(append([]byte{}, b...), make([]byte, 32-len(b))...) }
	preimage := []byte(types.CastVoteSighashDomain)
	for _, field := range [][]byte{vote.VoteRoundId, vote.RVpk, vote.VanNullifier, vote.VoteAuthorityNoteNew, vote.VoteCommitment} {
		preimage = append(preimage, pad(field)...)
	}
	preimage = append(preimage, pad([]byte{1, 0, 0, 0})...)
	preimage = append(preimage, pad([]byte{10, 0, 0, 0, 0, 0, 0, 0})...)
	preimage = append(preimage, vote.EaPkDigest...)
	want := blake2b.Sum256(preimage)
	require.Equal(t, want[:], types.ComputeCastVoteSighash(vote))
}
