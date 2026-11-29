//go:build halo2

package halo2

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/ffi/zkp"
	"github.com/valargroup/vote-sdk/testutil/proxytest"
)

// mustReadProxyDelegationFixture parses the ZKP #4 fixture
// ffi/zkp/testdata/<name>.
func mustReadProxyDelegationFixture(t *testing.T, name string) proxytest.ZKP4Fixture {
	t.Helper()
	return proxytest.DecodeZKP4Fixture(t, mustReadFixture(t, name))
}

// TestVerifyProxyDelegationProofFixtures verifies each real ZKP #4 fixture
// through zkp.Verifier, as the chain reaches the FFI. The ante's Halo2 tests
// check that the fixtures' roots and anchor heights follow the 0x09 anchor
// rule (contracts-v1 §5.1, step 8).
func TestVerifyProxyDelegationProofFixtures(t *testing.T) {
	require.False(t, IsMock, "this test requires the real Halo2 verifier")
	for _, name := range []string{"anchored", "registration", "single_share"} {
		t.Run(name, func(t *testing.T) {
			f := mustReadProxyDelegationFixture(t, "proxy_delegation_"+name+".bin")
			require.NoError(t, NewVerifier().VerifyProxyDelegation(f.Proof, f.Inputs))
		})
	}
}

// TestVerifyProxyDelegationProofRejectsMutations checks that a ZKP #4 proof
// fails once any public input or the proof changes, or when it is paired with
// another DC's public inputs.
func TestVerifyProxyDelegationProofRejectsMutations(t *testing.T) {
	require.False(t, IsMock, "this test requires the real Halo2 verifier")
	f := mustReadProxyDelegationFixture(t, "proxy_delegation_anchored.bin")
	other := mustReadProxyDelegationFixture(t, "proxy_delegation_single_share.bin")
	verify := NewVerifier().VerifyProxyDelegation

	// Flipping the low bit keeps a hash output canonical; flipping a
	// compressed point's sign bit negates the point.
	flipLowBit := func(b []byte) []byte { c := bytes.Clone(b); c[0] ^= 1; return c }
	negate := func(point []byte) []byte { c := bytes.Clone(point); c[31] ^= 0x80; return c }
	for _, tc := range []struct {
		name   string
		mutate func(*zkp.ProxyDelegationInputs)
	}{
		{"van_nullifier", func(in *zkp.ProxyDelegationInputs) { in.VanNullifier = flipLowBit(in.VanNullifier) }},
		{"r_vpk", func(in *zkp.ProxyDelegationInputs) { in.RVpk = negate(in.RVpk) }},
		{"vote_authority_note_new", func(in *zkp.ProxyDelegationInputs) {
			in.VoteAuthorityNoteNew = flipLowBit(in.VoteAuthorityNoteNew)
		}},
		{"delegation_commitment", func(in *zkp.ProxyDelegationInputs) {
			in.ProxyDelegationCommitment = flipLowBit(in.ProxyDelegationCommitment)
		}},
		{"vote_comm_tree_root", func(in *zkp.ProxyDelegationInputs) { in.VoteCommTreeRoot = flipLowBit(in.VoteCommTreeRoot) }},
		{"anchor_height", func(in *zkp.ProxyDelegationInputs) { in.AnchorHeight++ }},
		{"voting_round_id", func(in *zkp.ProxyDelegationInputs) { in.VoteRoundId = flipLowBit(in.VoteRoundId) }},
		{"ea_pk", func(in *zkp.ProxyDelegationInputs) { in.EaPk = negate(in.EaPk) }},
		{"dc_slot_nullifier", func(in *zkp.ProxyDelegationInputs) { in.DcSlotNullifier = flipLowBit(in.DcSlotNullifier) }},
		{"another_dc", func(in *zkp.ProxyDelegationInputs) { *in = other.Inputs }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			inputs := f.Inputs
			tc.mutate(&inputs)
			require.ErrorContains(t, verify(f.Proof, inputs), "proof verification failed")
		})
	}

	t.Run("proof_byte", func(t *testing.T) {
		proof := bytes.Clone(f.Proof)
		proof[len(proof)/2] ^= 1
		require.ErrorContains(t, verify(proof, f.Inputs), "proof verification failed")
	})
	t.Run("trailing_bytes", func(t *testing.T) {
		proof := append(bytes.Clone(f.Proof), "junk"...)
		require.ErrorContains(t, verify(proof, f.Inputs), "4 trailing unread bytes")
	})
}
