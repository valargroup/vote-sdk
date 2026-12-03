//go:build halo2

package halo2

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/crypto/p521"
	"github.com/valargroup/vote-sdk/ffi/votecommitment"
	"github.com/valargroup/vote-sdk/ffi/zkp"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// suite1Fixture is ffi/zkp/testdata/suite1_vote.json, written by the Rust
// fixture generator (make fixtures).
type suite1Fixture struct {
	RoundID              string   `json:"round_id"`
	RoundKey             string   `json:"round_key"`
	ProposalID           uint32   `json:"proposal_id"`
	VoteDecision         uint32   `json:"vote_decision"`
	AnchorHeight         uint64   `json:"anchor_height"`
	VoteProof            string   `json:"vote_proof"`
	VanNullifier         string   `json:"van_nullifier"`
	RVpk                 string   `json:"r_vpk"`
	VoteAuthorityNoteNew string   `json:"vote_authority_note_new"`
	VoteCommitment       string   `json:"vote_commitment"`
	VanTreeRoot          string   `json:"van_tree_root"`
	ShareIndex           uint32   `json:"share_index"`
	ShareComms           []string `json:"share_comms"`
	SharesHash           string   `json:"shares_hash"`
	PrimaryBlind         string   `json:"primary_blind"`
	ShareCommitment      string   `json:"share_commitment"`
	Ciphertext           string   `json:"ciphertext"`
	ShareNullifier       string   `json:"share_nullifier"`
	BridgeProof          string   `json:"bridge_proof"`
	MerklePath           string   `json:"merkle_path"`
	RevealTreeRoot       string   `json:"reveal_tree_root"`
	RevealProof          string   `json:"reveal_proof"`
}

func loadSuite1Fixture(t *testing.T) suite1Fixture {
	t.Helper()
	raw, err := os.ReadFile("../testdata/suite1_vote.json")
	require.NoError(t, err, "fixture missing; run: make fixtures")
	var f suite1Fixture
	require.NoError(t, json.Unmarshal(raw, &f))
	return f
}

func unhex(t *testing.T, s string) []byte {
	t.Helper()
	b, err := hex.DecodeString(s)
	require.NoError(t, err)
	return b
}

func to32(t *testing.T, s string) [32]byte {
	t.Helper()
	var out [32]byte
	require.Len(t, unhex(t, s), 32)
	copy(out[:], unhex(t, s))
	return out
}

func (f suite1Fixture) revealInputs(t *testing.T) zkp.Suite1RevealInputs {
	return zkp.Suite1RevealInputs{
		ShareNullifier:   unhex(t, f.ShareNullifier),
		ShareCommitment:  unhex(t, f.ShareCommitment),
		Ciphertext:       unhex(t, f.Ciphertext),
		ProposalId:       f.ProposalID,
		VoteDecision:     f.VoteDecision,
		VoteRoundId:      unhex(t, f.RoundID),
		VoteCommTreeRoot: unhex(t, f.RevealTreeRoot),
		RoundKey:         unhex(t, f.RoundKey),
	}
}

func TestSuite1VoteProof(t *testing.T) {
	f := loadSuite1Fixture(t)
	inputs := zkp.VoteCommitmentInputs{
		VanNullifier:         unhex(t, f.VanNullifier),
		RVpk:                 unhex(t, f.RVpk),
		VoteAuthorityNoteNew: unhex(t, f.VoteAuthorityNoteNew),
		VoteCommitment:       unhex(t, f.VoteCommitment),
		ProposalId:           f.ProposalID,
		VoteRoundId:          unhex(t, f.RoundID),
		AnchorHeight:         f.AnchorHeight,
		VoteCommTreeRoot:     unhex(t, f.VanTreeRoot),
	}
	proof := unhex(t, f.VoteProof)
	require.NoError(t, NewVerifier().VerifyVoteCommitmentSuite1(proof, inputs))

	inputs.ProposalId++
	require.Error(t, VerifyVoteProofSuite1(proof, inputs))
	// A suite 1 proof never verifies as a suite 0 proof.
	inputs.ProposalId--
	inputs.EaPk = make([]byte, 32)
	require.Error(t, VerifyVoteProof(proof, inputs))
}

func TestSuite1ShareRevealProof(t *testing.T) {
	f := loadSuite1Fixture(t)
	inputs := f.revealInputs(t)
	proof := unhex(t, f.RevealProof)
	require.NoError(t, NewVerifier().VerifyVoteShareSuite1(proof, inputs))

	// Swapping A and B changes ct_digest, so the proof no longer opens.
	ct := inputs.Ciphertext
	inputs.Ciphertext = append(append([]byte{}, ct[p521.PointSize:]...), ct[:p521.PointSize]...)
	require.Error(t, VerifyShareRevealProofSuite1(proof, inputs))
}

func TestSuite1Bridge(t *testing.T) {
	f := loadSuite1Fixture(t)
	proof := unhex(t, f.BridgeProof)
	require.NoError(t, NewVerifier().VerifyBridge(proof, f.revealInputs(t)))

	inputs := f.revealInputs(t)
	inputs.VoteDecision++
	require.Error(t, VerifyBridgeProof(proof, inputs), "decision is bound into the statement")

	inputs = f.revealInputs(t)
	inputs.RoundKey = append([]byte{}, inputs.Ciphertext[:p521.PointSize]...)
	require.Error(t, VerifyBridgeProof(proof, inputs), "round key is bound into the statement")

	require.Error(t, VerifyBridgeProof(proof[:143], f.revealInputs(t)))
}

func TestSuite1SharePayload(t *testing.T) {
	f := loadSuite1Fixture(t)
	var comms [16][32]byte
	for i, c := range f.ShareComms {
		comms[i] = to32(t, c)
	}
	sharesHash := to32(t, f.SharesHash)
	blind := to32(t, f.PrimaryBlind)
	commitment := to32(t, f.ShareCommitment)
	ct := unhex(t, f.Ciphertext)

	ok, err := votecommitment.ValidateSharePayloadSuite1(sharesHash, comms, blind, commitment, ct, f.ShareIndex)
	require.NoError(t, err)
	require.True(t, ok)

	ok, err = votecommitment.ValidateSharePayloadSuite1(sharesHash, comms, blind, commitment, ct, f.ShareIndex+1)
	require.NoError(t, err)
	require.False(t, ok, "the share must match the selected commitment")
}

func TestGenerateShareRevealSuite1RoundTrip(t *testing.T) {
	f := loadSuite1Fixture(t)
	var comms [16][32]byte
	for i, c := range f.ShareComms {
		comms[i] = to32(t, c)
	}
	var ct [types.P521CiphertextSize]byte
	copy(ct[:], unhex(t, f.Ciphertext))

	proof, nullifier, root, err := GenerateShareRevealProofSuite1(
		unhex(t, f.MerklePath), comms, to32(t, f.PrimaryBlind), to32(t, f.ShareCommitment), ct,
		f.ShareIndex, f.ProposalID, f.VoteDecision, to32(t, f.RoundID),
	)
	require.NoError(t, err)
	require.Equal(t, f.ShareNullifier, hex.EncodeToString(nullifier[:]))
	require.Equal(t, f.RevealTreeRoot, hex.EncodeToString(root[:]))
	require.NoError(t, VerifyShareRevealProofSuite1(proof, f.revealInputs(t)))
}
