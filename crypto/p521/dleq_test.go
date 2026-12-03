package p521

import (
	"bytes"
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPartialDecryptDLEQRejectsTampering checks a valid proof, then that
// changing the proof or any statement point makes it fail.
func TestPartialDecryptDLEQRejectsTampering(t *testing.T) {
	share, err := RandomScalar(rand.Reader)
	require.NoError(t, err)
	other, err := RandomScalar(rand.Reader)
	require.NoError(t, err)
	pk := NewGeneratorPoint()
	ct, err := Encrypt(pk, 5, rand.Reader)
	require.NoError(t, err)

	vk := new(Point).ScalarBaseMult(share)
	d := PartialDecrypt(share, ct.A)
	proof, err := GeneratePartialDecryptDLEQ(share, ct.A)
	require.NoError(t, err)
	require.Len(t, proof, dleqProofSize)
	require.NoError(t, VerifyPartialDecryptDLEQ(proof, vk, ct.A, d))

	flip := func(i int) []byte {
		b := bytes.Clone(proof)
		b[i] ^= 1
		return b
	}
	cases := map[string]struct {
		proof    []byte
		vk, a, d *Point
	}{
		"flipped challenge": {flip(0), vk, ct.A, d},
		"flipped response":  {flip(ScalarSize), vk, ct.A, d},
		"wrong partial":     {proof, vk, ct.A, PartialDecrypt(other, ct.A)},
		"wrong key":         {proof, new(Point).ScalarBaseMult(other), ct.A, d},
		"other ciphertext":  {proof, vk, ct.B, d},
		"identity partial":  {proof, vk, ct.A, NewIdentityPoint()},
		"short proof":       {proof[:dleqProofSize-1], vk, ct.A, d},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			require.Error(t, VerifyPartialDecryptDLEQ(tc.proof, tc.vk, tc.a, tc.d))
		})
	}
}
