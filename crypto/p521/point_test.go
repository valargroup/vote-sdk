package p521

import (
	"bytes"
	"crypto/elliptic"
	"crypto/rand"
	"math/big"
	"testing"

	"github.com/stretchr/testify/require"
)

// TestPointEncodingIsStrict round trips G' and rejects every encoding that
// section 1 of voting-circuits docs/suite1.md rules out.
func TestPointEncodingIsStrict(t *testing.T) {
	g := NewGeneratorPoint()
	enc, err := g.Bytes()
	require.NoError(t, err)
	require.Len(t, enc, PointSize)
	decoded, err := new(Point).SetBytes(enc)
	require.NoError(t, err)
	require.Equal(t, 1, decoded.Equal(g))

	_, err = NewIdentityPoint().Bytes()
	require.Error(t, err, "the identity has no 67-byte encoding")

	// An x that is not on the curve: try small values until one has no root.
	offCurve := make([]byte, PointSize)
	offCurve[0] = 0x02
	for x := byte(1); ; x++ {
		offCurve[PointSize-1] = x
		if _, err := new(Point).SetBytes(offCurve); err != nil {
			break
		}
	}

	nonCanonicalX := bytes.Repeat([]byte{0xff}, PointSize)
	nonCanonicalX[0] = 0x02
	withPrefix := func(prefix byte) []byte {
		b := bytes.Clone(enc)
		b[0] = prefix
		return b
	}
	cases := map[string][]byte{
		"infinity byte":       {0x00},
		"67 zero bytes":       make([]byte, PointSize),
		"uncompressed":        g.p.Bytes(),
		"prefix 0x04":         withPrefix(0x04),
		"compact prefix 0x05": withPrefix(0x05),
		"too short":           enc[:PointSize-1],
		"too long":            append(bytes.Clone(enc), 0),
		"x not below p":       nonCanonicalX,
		"x not on curve":      offCurve,
	}
	for name, b := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := new(Point).SetBytes(b)
			require.Error(t, err)
		})
	}
}

// TestScalarEncoding checks the canonical 66-byte bound and that ToScalar_n
// matches LE(b) mod n.
func TestScalarEncoding(t *testing.T) {
	n := elliptic.P521().Params().N
	le := func(v *big.Int, size int) []byte {
		b := v.FillBytes(make([]byte, size))
		reverse(b)
		return b
	}

	nMinusOne := new(big.Int).Sub(n, big.NewInt(1))
	s, err := new(Scalar).SetBytes(le(nMinusOne, ScalarSize))
	require.NoError(t, err)
	require.Equal(t, le(nMinusOne, ScalarSize), s.Bytes())

	_, err = new(Scalar).SetBytes(le(n, ScalarSize))
	require.Error(t, err, "n is not canonical")
	_, err = new(Scalar).SetBytes(make([]byte, ScalarSize-1))
	require.Error(t, err)

	// ToScalar_n matches LE(b) mod n on random and all-ones input.
	random := make([]byte, uniformSize)
	_, err = rand.Read(random)
	require.NoError(t, err)
	for _, b := range [][]byte{random, bytes.Repeat([]byte{0xff}, uniformSize)} {
		be := bytes.Clone(b)
		reverse(be)
		want := new(big.Int).Mod(new(big.Int).SetBytes(be), n)
		got, err := new(Scalar).setUniformBytes(b)
		require.NoError(t, err)
		require.Equal(t, le(want, ScalarSize), got.Bytes())
	}
	_, err = new(Scalar).setUniformBytes(random[:64])
	require.Error(t, err)
}
