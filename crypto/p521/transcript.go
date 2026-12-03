package p521

import (
	"encoding/binary"
	"hash"
	"io"

	"golang.org/x/crypto/blake2b"
)

// Domain tags for the suite 1 hashes in this package.
const (
	partialDecryptDLEQTag = "ShieldedVote-pd-dleq-v1"
	constantTermProofTag  = "ShieldedVote-dkg-pok-v1"
	dealInfoTag           = "ShieldedVote-dkg-deal-v1"
)

// newTranscript returns unpersonalized BLAKE2b-512 that has absorbed
// LP(tag).
func newTranscript(tag string) hash.Hash {
	h, err := blake2b.New512(nil)
	if err != nil {
		panic("p521: blake2b: " + err.Error())
	}
	writeLP(h, []byte(tag))
	return h
}

// writeLP writes LP(b) = u32le(len(b)) || b.
func writeLP(w io.Writer, b []byte) {
	var n [4]byte
	binary.LittleEndian.PutUint32(n[:], uint32(len(b)))
	w.Write(n[:])
	w.Write(b)
}

// writePoints writes each point's 67-byte encoding. It fails on the
// identity, which rejects identity inputs and commitments.
func writePoints(h hash.Hash, points ...*Point) error {
	for _, p := range points {
		b, err := p.Bytes()
		if err != nil {
			return err
		}
		h.Write(b)
	}
	return nil
}

// challengeScalar returns the transcript digest read as a little-endian
// integer. It's below 2^512 < n, so the challenge needs no reduction.
func challengeScalar(h hash.Hash) *Scalar {
	nat, err := natFromLE(h.Sum(nil))
	if err != nil {
		panic("p521: challenge exceeds n")
	}
	return &Scalar{nat}
}
