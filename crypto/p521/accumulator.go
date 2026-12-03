package p521

import (
	"bytes"
	"fmt"
)

// identityEncoding stands for the identity in stored tally state. The
// identity has no SEC 1 compressed encoding, yet a sum of valid shares can
// reach it (for example r2 = n - r1 cancels A). So accumulators, the partial
// decryptions of an identity A, and their genesis records store the identity
// as 67 zero bytes, which no strict point decodes to.
var identityEncoding = make([]byte, PointSize)

// MarshalStatePoint encodes p for stored tally state: the 67-byte compressed
// point, or 67 zero bytes for the identity.
func MarshalStatePoint(p *Point) []byte {
	if b, err := p.Bytes(); err == nil {
		return b
	}
	return bytes.Clone(identityEncoding)
}

// UnmarshalStatePoint decodes MarshalStatePoint's encoding: 67 zero bytes
// give the identity and anything else must be a strict compressed point.
func UnmarshalStatePoint(b []byte) (*Point, error) {
	if bytes.Equal(b, identityEncoding) {
		return NewIdentityPoint(), nil
	}
	return new(Point).SetBytes(b)
}

// MarshalAccumulator encodes a tally accumulator (sum A, sum B) as
// MarshalStatePoint(A) || MarshalStatePoint(B), 134 bytes.
func MarshalAccumulator(ct *Ciphertext) []byte {
	return append(MarshalStatePoint(ct.A), MarshalStatePoint(ct.B)...)
}

// UnmarshalAccumulator decodes MarshalAccumulator's encoding.
func UnmarshalAccumulator(data []byte) (*Ciphertext, error) {
	if len(data) != CiphertextSize {
		return nil, fmt.Errorf("p521: accumulator must be %d bytes, got %d", CiphertextSize, len(data))
	}
	a, err := UnmarshalStatePoint(data[:PointSize])
	if err != nil {
		return nil, fmt.Errorf("p521: accumulator A: %w", err)
	}
	b, err := UnmarshalStatePoint(data[PointSize:])
	if err != nil {
		return nil, fmt.Errorf("p521: accumulator B: %w", err)
	}
	return &Ciphertext{A: a, B: b}, nil
}

// IsIdentity reports whether p is the identity.
func (p *Point) IsIdentity() bool {
	return p.p.IsInfinity() == 1
}
