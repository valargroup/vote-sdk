// Package p521 is the suite 1 tally cryptography on NIST P-521: constant-time
// scalars, strict point encodings, ElGamal with DLEQ-proven partial
// decryption, Shamir and Feldman dealing, BSGS, and HPKE deal transport. It
// mirrors crypto/elgamal, crypto/shamir and crypto/ecies, which stay the
// suite 0 (Pallas) implementations.
//
// Encodings follow section 1 of voting-circuits docs/suite1.md: points are
// 67-byte SEC 1 compressed, scalars are 66 bytes little-endian, and every
// hash is unpersonalized BLAKE2b over LP-framed input.
package p521

import (
	"errors"

	"filippo.io/nistec"
)

// PointSize is the wire size of a point: 67 bytes, SEC 1 compressed.
const PointSize = 67

var (
	errPointEncoding = errors.New("p521: invalid point encoding")
	errIdentity      = errors.New("p521: point is the identity")
)

// Point is a P-521 group element. Operands must come from a constructor or a
// setter. A zero Point works only as a receiver.
type Point struct {
	p *nistec.P521Point
}

// NewIdentityPoint returns the identity.
func NewIdentityPoint() *Point {
	return &Point{nistec.NewP521Point()}
}

// NewGeneratorPoint returns the standard generator G'.
func NewGeneratorPoint() *Point {
	return &Point{nistec.NewP521Point().SetGenerator()}
}

// SetBytes decodes a point from exactly 67 bytes with a 0x02 or 0x03 prefix
// and a canonical x on the curve. nistec also accepts the identity and
// uncompressed forms, so those are rejected before it sees them.
func (p *Point) SetBytes(b []byte) (*Point, error) {
	if len(b) != PointSize || (b[0] != 2 && b[0] != 3) {
		return nil, errPointEncoding
	}
	q, err := nistec.NewP521Point().SetBytes(b)
	if err != nil {
		return nil, errPointEncoding
	}
	p.p = q
	return p, nil
}

// Bytes returns the 67-byte compressed encoding of p. The identity has no
// such encoding, so it returns an error.
func (p *Point) Bytes() ([]byte, error) {
	if p.p.IsInfinity() == 1 {
		return nil, errIdentity
	}
	return p.p.BytesCompressed(), nil
}

// set sets p = q.
func (p *Point) set(q *Point) *Point {
	p.p = nistec.NewP521Point().Set(q.p)
	return p
}

// Add sets p = q + r.
func (p *Point) Add(q, r *Point) *Point {
	p.p = nistec.NewP521Point().Add(q.p, r.p)
	return p
}

// Sub sets p = q - r.
func (p *Point) Sub(q, r *Point) *Point {
	neg := nistec.NewP521Point().Negate(r.p)
	p.p = neg.Add(q.p, neg)
	return p
}

// ScalarMult sets p = [s]q in constant time.
func (p *Point) ScalarMult(s *Scalar, q *Point) *Point {
	r, err := nistec.NewP521Point().ScalarMult(q.p, s.bytesBE())
	if err != nil {
		panic("p521: ScalarMult: " + err.Error())
	}
	p.p = r
	return p
}

// ScalarBaseMult sets p = [s]G' in constant time.
func (p *Point) ScalarBaseMult(s *Scalar) *Point {
	r, err := nistec.NewP521Point().ScalarBaseMult(s.bytesBE())
	if err != nil {
		panic("p521: ScalarBaseMult: " + err.Error())
	}
	p.p = r
	return p
}

// Equal returns 1 if p == q and 0 otherwise, in constant time.
func (p *Point) Equal(q *Point) int {
	return p.p.Equal(q.p)
}

// generatorBytes is the compressed encoding of G', bound into proofs.
var generatorBytes = NewGeneratorPoint().p.BytesCompressed()
