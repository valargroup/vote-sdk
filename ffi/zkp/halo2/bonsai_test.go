//go:build halo2

package halo2

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/valargroup/vote-sdk/ffi/zkp"
)

func bonsaiInputs(raw []byte) zkp.BonsaiDelegationInputs {
	raw = bytes.Clone(raw)
	return zkp.BonsaiDelegationInputs{
		VoteRoundId:     raw[0:32],
		AddressListRoot: raw[32:64],
		BonsaiNullifier: raw[64:96],
		VanCmx:          raw[96:128],
		MessageTag:      raw[128:160],
	}
}

func TestBonsaiDelegationProof(t *testing.T) {
	fixture := mustReadFixture(t, "bonsai_alice.bin")
	raw, proof := fixture[:160], fixture[160:]
	require.NoError(t, VerifyBonsaiDelegationProof(proof, bonsaiInputs(raw)))

	for i, name := range []string{"round", "address list", "nullifier", "VAN", "message tag"} {
		t.Run("changed "+name, func(t *testing.T) {
			changed := bytes.Clone(raw)
			changed[i*32] ^= 1
			require.ErrorContains(t, VerifyBonsaiDelegationProof(proof, bonsaiInputs(changed)), "code -2")
		})
	}
	for _, at := range []int{0, len(proof) / 2, len(proof) - 1} {
		changed := bytes.Clone(proof)
		changed[at] ^= 1
		require.Error(t, VerifyBonsaiDelegationProof(changed, bonsaiInputs(raw)), "byte %d", at)
	}
	require.Error(t, VerifyBonsaiDelegationProof(append(bytes.Clone(proof), 0), bonsaiInputs(raw)))
	require.Error(t, VerifyBonsaiDelegationProof(proof[:len(proof)-1], bonsaiInputs(raw)))
	require.Error(t, VerifyBonsaiDelegationProof(nil, bonsaiInputs(raw)))

	nonCanonical := bonsaiInputs(raw)
	nonCanonical.BonsaiNullifier = bytes.Repeat([]byte{0xff}, 32)
	require.ErrorContains(t, VerifyBonsaiDelegationProof(proof, nonCanonical), "bonsai_nullifier")
}
