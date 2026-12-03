package p521

import (
	"fmt"
	"io"
)

// CiphertextSize is the wire size of a ciphertext: A || B.
const CiphertextSize = 2 * PointSize

// Ciphertext is an additively homomorphic ElGamal ciphertext
// (A, B) = ([r]G', [v]G' + [r]Y').
type Ciphertext struct {
	A *Point
	B *Point
}

// Encrypt encrypts v under pk with randomness from rng. Voters encrypt in
// zcash_voting, so this serves tests.
func Encrypt(pk *Point, v uint64, rng io.Reader) (*Ciphertext, error) {
	r, err := RandomScalar(rng)
	if err != nil {
		return nil, fmt.Errorf("p521: Encrypt: %w", err)
	}
	rY := new(Point).ScalarMult(r, pk)
	return &Ciphertext{
		A: new(Point).ScalarBaseMult(r),
		B: rY.Add(ValuePoint(v), rY),
	}, nil
}

// HomomorphicAdd returns a + b, which encrypts the sum of their plaintexts.
func HomomorphicAdd(a, b *Ciphertext) *Ciphertext {
	return &Ciphertext{
		A: new(Point).Add(a.A, b.A),
		B: new(Point).Add(a.B, b.B),
	}
}

// ValuePoint returns [v]G', the point a decrypted total of v reduces to.
func ValuePoint(v uint64) *Point {
	return new(Point).ScalarBaseMult(new(Scalar).setUint64(v))
}

// UnmarshalCiphertext decodes A || B with the strict point rules.
func UnmarshalCiphertext(data []byte) (*Ciphertext, error) {
	if len(data) != CiphertextSize {
		return nil, fmt.Errorf("p521: UnmarshalCiphertext: expected %d bytes, got %d", CiphertextSize, len(data))
	}
	a, err := new(Point).SetBytes(data[:PointSize])
	if err != nil {
		return nil, fmt.Errorf("p521: UnmarshalCiphertext: A: %w", err)
	}
	b, err := new(Point).SetBytes(data[PointSize:])
	if err != nil {
		return nil, fmt.Errorf("p521: UnmarshalCiphertext: B: %w", err)
	}
	return &Ciphertext{A: a, B: b}, nil
}
