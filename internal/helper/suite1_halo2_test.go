//go:build halo2

package helper

import (
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/ffi/sharetracking"
	"github.com/valargroup/vote-sdk/ffi/votecommitment"
	"github.com/valargroup/vote-sdk/ffi/zkp/halo2"
)

// TestSubmitShareSuite1IntakeRealFixture runs the production suite 1 intake
// checks (Poseidon payload check, share nullifier, Rust bridge verifier) on
// the generated fixture and checks that the real share is queued.
func TestSubmitShareSuite1IntakeRealFixture(t *testing.T) {
	raw, err := os.ReadFile("../../ffi/zkp/testdata/suite1_vote.json")
	require.NoError(t, err)
	var f struct {
		RoundID         string   `json:"round_id"`
		RoundKey        string   `json:"round_key"`
		ProposalID      uint32   `json:"proposal_id"`
		VoteDecision    uint32   `json:"vote_decision"`
		VoteCommitment  string   `json:"vote_commitment"`
		ShareIndex      uint32   `json:"share_index"`
		ShareComms      []string `json:"share_comms"`
		SharesHash      string   `json:"shares_hash"`
		PrimaryBlind    string   `json:"primary_blind"`
		ShareCommitment string   `json:"share_commitment"`
		Ciphertext      string   `json:"ciphertext"`
		BridgeProof     string   `json:"bridge_proof"`
	}
	require.NoError(t, json.Unmarshal(raw, &f))
	b64 := func(h string) string {
		b, err := hex.DecodeString(h)
		require.NoError(t, err)
		return base64.StdEncoding.EncodeToString(b)
	}
	comms := make([]string, len(f.ShareComms))
	for i, c := range f.ShareComms {
		comms[i] = b64(c)
	}
	payload := SharePayload{
		VoteRoundID:  f.RoundID,
		SharesHash:   b64(f.SharesHash),
		ProposalID:   f.ProposalID,
		VoteDecision: f.VoteDecision,
		P521Share: &P521ShareWire{
			ShareIndex:  f.ShareIndex,
			Commitment:  b64(f.ShareCommitment),
			Ciphertext:  b64(f.Ciphertext),
			BridgeProof: b64(f.BridgeProof),
		},
		ShareComms:   comms,
		PrimaryBlind: b64(f.PrimaryBlind),
	}

	var leaf [32]byte
	vc, err := hex.DecodeString(f.VoteCommitment)
	require.NoError(t, err)
	copy(leaf[:], vc)
	roundKey, err := hex.DecodeString(f.RoundKey)
	require.NoError(t, err)
	deps := Suite1Deps{
		PayloadValidator: votecommitment.ValidateSharePayloadSuite1,
		ShareNullifier:   sharetracking.ShareNullifierHash,
		VerifyBridge:     halo2.NewVerifier().VerifyBridge,
	}
	router, _ := suite1TestRouter(t, 1, roundKey, deps, leaf, votecommitment.VoteCommitmentHash)

	w := postShare(t, router, payload)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
}
