package p521

import (
	"crypto/elliptic"
	"errors"
	"fmt"
	"io"

	"filippo.io/bigmod"
)

const (
	// ScalarSize is the wire size of a scalar: 66 bytes, little-endian.
	ScalarSize = 66
	// uniformSize is the input size of ToScalar_n.
	uniformSize = 128
)

var (
	// scalarOrder is the P-521 group order n. math/big only touches this
	// public constant.
	scalarOrder = func() *bigmod.Modulus {
		m, err := bigmod.NewModulus(elliptic.P521().Params().N.FillBytes(make([]byte, ScalarSize)))
		if err != nil {
			panic("p521: bad modulus: " + err.Error())
		}
		return m
	}()
	// twoTo512 is 2^512, which is below n.
	twoTo512 = mustNat(append([]byte{1}, make([]byte, 64)...))

	errScalarEncoding = errors.New("p521: invalid scalar encoding")
)

// Scalar is an integer mod n with constant-time arithmetic. Operands must
// come from NewScalar, RandomScalar or a setter. A zero Scalar works only as a
// receiver.
type Scalar struct {
	nat *bigmod.Nat
}

// NewScalar returns the scalar 0.
func NewScalar() *Scalar {
	return &Scalar{bigmod.NewNat().ExpandFor(scalarOrder)}
}

// RandomScalar reads 128 bytes from rng and reduces them mod n
// (ToScalar_n), so the result is uniform up to a 2^-503 bias.
func RandomScalar(rng io.Reader) (*Scalar, error) {
	var b [uniformSize]byte
	defer clear(b[:])
	if _, err := io.ReadFull(rng, b[:]); err != nil {
		return nil, fmt.Errorf("p521: read randomness: %w", err)
	}
	return new(Scalar).setUniformBytes(b[:])
}

// setUniformBytes sets s = LE(b) mod n for exactly 128 bytes of b, which is
// ToScalar_n.
func (s *Scalar) setUniformBytes(b []byte) (*Scalar, error) {
	if len(b) != uniformSize {
		return nil, errScalarEncoding
	}
	// LE(b) = lo + 2^512*hi, and lo, hi < 2^512 < n load without reduction.
	lo, err := natFromLE(b[:64])
	if err != nil {
		return nil, err
	}
	hi, err := natFromLE(b[64:])
	if err != nil {
		return nil, err
	}
	s.nat = lo.Add(hi.Mul(twoTo512, scalarOrder), scalarOrder)
	return s, nil
}

// SetBytes sets s from its 66-byte little-endian wire encoding, rejecting
// values that aren't below n.
func (s *Scalar) SetBytes(b []byte) (*Scalar, error) {
	if len(b) != ScalarSize {
		return nil, errScalarEncoding
	}
	nat, err := natFromLE(b)
	if err != nil {
		return nil, err
	}
	s.nat = nat
	return s, nil
}

// setUint64 sets s = v.
func (s *Scalar) setUint64(v uint64) *Scalar {
	var be [8]byte
	for i := range be {
		be[7-i] = byte(v >> (8 * i))
	}
	s.nat = mustNat(be[:])
	return s
}

// Bytes returns the 66-byte little-endian wire encoding of s.
func (s *Scalar) Bytes() []byte {
	b := s.bytesBE()
	reverse(b)
	return b
}

// bytesBE returns s as 66 big-endian bytes, the form nistec and crypto/ecdh
// take.
func (s *Scalar) bytesBE() []byte {
	return s.nat.Bytes(scalarOrder)
}

// set sets s = x.
func (s *Scalar) set(x *Scalar) *Scalar {
	s.nat = cloneNat(x.nat)
	return s
}

// Add sets s = x + y mod n.
func (s *Scalar) Add(x, y *Scalar) *Scalar {
	s.nat = cloneNat(x.nat).Add(y.nat, scalarOrder)
	return s
}

// Sub sets s = x - y mod n.
func (s *Scalar) Sub(x, y *Scalar) *Scalar {
	s.nat = cloneNat(x.nat).Sub(y.nat, scalarOrder)
	return s
}

// mul sets s = x * y mod n.
func (s *Scalar) mul(x, y *Scalar) *Scalar {
	s.nat = cloneNat(x.nat).Mul(y.nat, scalarOrder)
	return s
}

// invertVarTime sets s = 1/x mod n in variable time, so it must only see
// public values such as Lagrange denominators. It fails for x = 0.
func (s *Scalar) invertVarTime(x *Scalar) (*Scalar, error) {
	inv, ok := bigmod.NewNat().InverseVarTime(x.nat, scalarOrder)
	if !ok {
		return nil, errors.New("p521: scalar has no inverse")
	}
	s.nat = inv
	return s, nil
}

// equal returns 1 if s == x and 0 otherwise, in constant time.
func (s *Scalar) equal(x *Scalar) int {
	return int(s.nat.Equal(x.nat))
}

// scalarFromIndex returns a Shamir index as a scalar. Callers check i > 0.
func scalarFromIndex(i int) *Scalar {
	return new(Scalar).setUint64(uint64(i))
}

// natFromLE loads a little-endian value below n.
func natFromLE(le []byte) (*bigmod.Nat, error) {
	be := make([]byte, len(le))
	defer clear(be)
	copy(be, le)
	reverse(be)
	nat, err := bigmod.NewNat().SetBytes(be, scalarOrder)
	if err != nil {
		return nil, errScalarEncoding
	}
	return nat, nil
}

// cloneNat copies a value already reduced mod n.
func cloneNat(x *bigmod.Nat) *bigmod.Nat {
	return bigmod.NewNat().ExpandFor(scalarOrder).Add(x, scalarOrder)
}

// mustNat loads a big-endian constant below n.
func mustNat(be []byte) *bigmod.Nat {
	nat, err := bigmod.NewNat().SetBytes(be, scalarOrder)
	if err != nil {
		panic("p521: bad scalar constant: " + err.Error())
	}
	return nat
}

// reverse reverses b in place.
func reverse(b []byte) {
	for i, j := 0, len(b)-1; i < j; i, j = i+1, j-1 {
		b[i], b[j] = b[j], b[i]
	}
}
