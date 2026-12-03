package p521

import (
	"bytes"
	"crypto/rand"
	"testing"
)

// TestAccumulatorCancellingShares is the malicious-wallet case: two shares
// with r2 = n - r1 and v = 0 sum to an identity accumulator, which must
// round-trip through the stored encoding rather than fail.
func TestAccumulatorCancellingShares(t *testing.T) {
	pk := new(Point).ScalarBaseMult(mustRandom(t))
	r1 := mustRandom(t)
	r2 := new(Scalar).Sub(NewScalar(), r1)
	share := func(r *Scalar) *Ciphertext {
		rY := new(Point).ScalarMult(r, pk)
		return &Ciphertext{A: new(Point).ScalarBaseMult(r), B: rY}
	}
	sum := HomomorphicAdd(share(r1), share(r2))
	if !sum.A.IsIdentity() || !sum.B.IsIdentity() {
		t.Fatal("expected both halves to cancel")
	}

	enc := MarshalAccumulator(sum)
	if !bytes.Equal(enc, make([]byte, CiphertextSize)) {
		t.Fatalf("identity halves must encode as zero bytes, got %x", enc)
	}
	dec, err := UnmarshalAccumulator(enc)
	if err != nil {
		t.Fatal(err)
	}
	if !dec.A.IsIdentity() || !dec.B.IsIdentity() {
		t.Fatal("zero bytes must decode to the identity")
	}

	// Adding a share to the identity accumulator gives that share back.
	next := share(mustRandom(t))
	got := MarshalAccumulator(HomomorphicAdd(dec, next))
	if !bytes.Equal(got, MarshalAccumulator(next)) {
		t.Fatal("identity accumulator is not neutral")
	}

	// A message ciphertext never takes the sentinel.
	if _, err := UnmarshalCiphertext(enc); err == nil {
		t.Fatal("strict decoding must reject the identity sentinel")
	}
}

func mustRandom(t *testing.T) *Scalar {
	t.Helper()
	s, err := RandomScalar(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return s
}
