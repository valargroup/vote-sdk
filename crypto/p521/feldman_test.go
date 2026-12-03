package p521

import (
	"bytes"
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestJointFeldman deals from three dealers and runs the individual and
// combined share checks the ceremony performs.
func TestJointFeldman(t *testing.T) {
	const threshold, validators = 3, 4
	var (
		contributions  [][]*Point
		combinedSecret = NewScalar()
		combinedShares = make([]*Scalar, validators)
	)
	for i := range combinedShares {
		combinedShares[i] = NewScalar()
	}
	for dealer := 0; dealer < 3; dealer++ {
		secret, err := RandomScalar(rand.Reader)
		require.NoError(t, err)
		shares, coeffs, err := Split(secret, threshold, validators)
		require.NoError(t, err)
		commitments := FeldmanCommit(coeffs)
		for _, s := range shares {
			ok, err := VerifyFeldmanShare(commitments, s.Index, s.Value)
			require.NoError(t, err)
			require.True(t, ok)
			combinedShares[s.Index-1].Add(combinedShares[s.Index-1], s.Value)
		}
		bad := new(Scalar).Add(shares[1].Value, new(Scalar).setUint64(1))
		ok, err := VerifyFeldmanShare(commitments, shares[1].Index, bad)
		require.NoError(t, err)
		require.False(t, ok, "a bad share must fail")

		contributions = append(contributions, commitments)
		combinedSecret.Add(combinedSecret, secret)
	}

	combined, err := CombineCommitments(contributions)
	require.NoError(t, err)
	require.Equal(t, 1, combined[0].Equal(new(Point).ScalarBaseMult(combinedSecret)))
	for i, s := range combinedShares {
		ok, err := VerifyFeldmanShare(combined, i+1, s)
		require.NoError(t, err)
		require.True(t, ok)
	}
	ok, err := VerifyFeldmanShare(combined, 1, combinedShares[1])
	require.NoError(t, err)
	require.False(t, ok, "a share for another index must fail the combined check")

	_, err = CombineCommitments([][]*Point{contributions[0], contributions[1][:2]})
	require.Error(t, err)
}

// TestConstantTermProof checks the dealer proof round trip and that it fails
// under any other chain, round, dealer, commitment order or proof byte.
func TestConstantTermProof(t *testing.T) {
	secret, err := RandomScalar(rand.Reader)
	require.NoError(t, err)
	_, coeffs, err := Split(secret, 3, 4)
	require.NoError(t, err)
	var encoded [][]byte
	for _, c := range FeldmanCommit(coeffs) {
		b, err := c.Bytes()
		require.NoError(t, err)
		encoded = append(encoded, b)
	}
	round := []byte("round-1")
	proof, err := GenerateConstantTermProof(secret, "chain", round, "dealer", encoded)
	require.NoError(t, err)
	require.Len(t, proof, constantTermProofSize)
	require.NoError(t, VerifyConstantTermProof(proof, "chain", round, "dealer", encoded))

	other, err := RandomScalar(rand.Reader)
	require.NoError(t, err)
	_, err = GenerateConstantTermProof(other, "chain", round, "dealer", encoded)
	require.Error(t, err, "the secret must match C_0")

	swapped := [][]byte{encoded[0], encoded[2], encoded[1]}
	tampered := bytes.Clone(proof)
	tampered[PointSize] ^= 1
	require.Error(t, VerifyConstantTermProof(proof, "other-chain", round, "dealer", encoded))
	require.Error(t, VerifyConstantTermProof(proof, "chain", []byte("round-2"), "dealer", encoded))
	require.Error(t, VerifyConstantTermProof(proof, "chain", round, "other-dealer", encoded))
	require.Error(t, VerifyConstantTermProof(proof, "chain", round, "dealer", swapped))
	require.Error(t, VerifyConstantTermProof(tampered, "chain", round, "dealer", encoded))
}
