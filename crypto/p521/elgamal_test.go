package p521

import (
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestThresholdTallyRoundTrip runs the tally path end to end: deal a round
// key, encrypt and add shares, wire round trip, partial decryptions with
// proofs from a subset of validators, Lagrange combination and BSGS.
func TestThresholdTallyRoundTrip(t *testing.T) {
	secret, err := RandomScalar(rand.Reader)
	require.NoError(t, err)
	shares, coeffs, err := Split(secret, 3, 5)
	require.NoError(t, err)
	commitments := FeldmanCommit(coeffs)
	roundKey := commitments[0]

	values := [][]uint64{{7, 0, 1 << 27}, {0}}
	var cts []*Ciphertext
	for _, entry := range values {
		var sum *Ciphertext
		for _, v := range entry {
			ct, err := Encrypt(roundKey, v, rand.Reader)
			require.NoError(t, err)
			if sum == nil {
				sum = ct
			} else {
				sum = HomomorphicAdd(sum, ct)
			}
		}
		wire := MarshalAccumulator(sum)
		require.Len(t, wire, CiphertextSize)
		decoded, err := UnmarshalCiphertext(wire)
		require.NoError(t, err)
		cts = append(cts, decoded)
	}

	// Validators 1, 3 and 5 decrypt.
	entries := make([][]PartialDecryption, len(cts))
	for i, ct := range cts {
		for _, share := range []Share{shares[0], shares[2], shares[4]} {
			d := PartialDecrypt(share.Value, ct.A)
			proof, err := GeneratePartialDecryptDLEQ(share.Value, ct.A)
			require.NoError(t, err)
			vk, err := EvalCommitmentPolynomial(commitments, share.Index)
			require.NoError(t, err)
			require.NoError(t, VerifyPartialDecryptDLEQ(proof, vk, ct.A, d))
			entries[i] = append(entries[i], PartialDecryption{Index: share.Index, D: d})
		}
	}
	combined, err := CombinePartialsBatch(entries, 3)
	require.NoError(t, err)

	for i, ct := range cts {
		var want uint64
		for _, v := range values[i] {
			want += v
		}
		vG := new(Point).Sub(ct.B, combined[i])
		require.Equal(t, 1, vG.Equal(ValuePoint(want)))
		got, err := SolveBSGS(vG)
		require.NoError(t, err)
		require.Equal(t, want, got)
	}

	_, err = CombinePartials(entries[0][:2], 3)
	require.Error(t, err, "fewer than t partials")
}
