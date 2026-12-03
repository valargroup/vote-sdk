package p521

import (
	"crypto/rand"
	"errors"
	"fmt"
)

// dleqProofSize is the size of a partial decryption proof: c || z.
const dleqProofSize = 2 * ScalarSize

// GeneratePartialDecryptDLEQ proves that D = [share]A was computed with the
// scalar behind VK = [share]G', that is log_G'(VK) = log_A(D). It's a
// Chaum-Pedersen proof with a fresh random nonce, encoded as c || z.
func GeneratePartialDecryptDLEQ(share *Scalar, A *Point) ([]byte, error) {
	vk := new(Point).ScalarBaseMult(share)
	d := PartialDecrypt(share, A)
	k, err := RandomScalar(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("p521: GeneratePartialDecryptDLEQ: %w", err)
	}
	r1 := new(Point).ScalarBaseMult(k)
	r2 := new(Point).ScalarMult(k, A)
	c, err := partialDecryptChallenge(vk, A, d, r1, r2)
	if err != nil {
		return nil, fmt.Errorf("p521: GeneratePartialDecryptDLEQ: %w", err)
	}
	z := new(Scalar).Add(k, new(Scalar).mul(c, share))
	return append(c.Bytes(), z.Bytes()...), nil
}

// VerifyPartialDecryptDLEQ checks a proof from GeneratePartialDecryptDLEQ
// that log_G'(VK) = log_A(D). VK, A, D and the recomputed commitments must
// not be the identity.
func VerifyPartialDecryptDLEQ(proof []byte, VK, A, D *Point) error {
	if len(proof) != dleqProofSize {
		return fmt.Errorf("p521: VerifyPartialDecryptDLEQ: expected %d bytes, got %d", dleqProofSize, len(proof))
	}
	c, err := new(Scalar).SetBytes(proof[:ScalarSize])
	if err != nil {
		return fmt.Errorf("p521: VerifyPartialDecryptDLEQ: challenge: %w", err)
	}
	z, err := new(Scalar).SetBytes(proof[ScalarSize:])
	if err != nil {
		return fmt.Errorf("p521: VerifyPartialDecryptDLEQ: response: %w", err)
	}
	// R1 = [z]G' - [c]VK and R2 = [z]A - [c]D.
	r1 := new(Point).ScalarBaseMult(z)
	r1.Sub(r1, new(Point).ScalarMult(c, VK))
	r2 := new(Point).ScalarMult(z, A)
	r2.Sub(r2, new(Point).ScalarMult(c, D))
	expected, err := partialDecryptChallenge(VK, A, D, r1, r2)
	if err != nil {
		return fmt.Errorf("p521: VerifyPartialDecryptDLEQ: %w", err)
	}
	if expected.equal(c) != 1 {
		return errors.New("p521: VerifyPartialDecryptDLEQ: proof verification failed")
	}
	return nil
}

// partialDecryptChallenge computes
// c = LE(BLAKE2b-512(LP(tag) || G' || VK || A || D || R1 || R2)).
func partialDecryptChallenge(vk, a, d, r1, r2 *Point) (*Scalar, error) {
	h := newTranscript(partialDecryptDLEQTag)
	h.Write(generatorBytes)
	if err := writePoints(h, vk, a, d, r1, r2); err != nil {
		return nil, err
	}
	return challengeScalar(h), nil
}
