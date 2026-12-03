package p521

import (
	"crypto/rand"
	"encoding/binary"
	"errors"
	"fmt"
)

// constantTermProofSize is the size of a dealer's proof of knowledge: R || z.
const constantTermProofSize = PointSize + ScalarSize

// GenerateConstantTermProof proves knowledge of the secret behind the first
// Feldman commitment, bound to the chain, round, dealer and the dealer's
// whole encoded commitment vector. It's a Schnorr proof encoded as R || z.
func GenerateConstantTermProof(
	secret *Scalar,
	chainID string,
	roundID []byte,
	dealer string,
	commitments [][]byte,
) ([]byte, error) {
	constant, err := constantTermPoint(commitments)
	if err != nil {
		return nil, err
	}
	if new(Point).ScalarBaseMult(secret).Equal(constant) != 1 {
		return nil, errors.New("p521: constant-term proof: secret does not match commitment")
	}
	k, err := RandomScalar(rand.Reader)
	if err != nil {
		return nil, fmt.Errorf("p521: constant-term proof: %w", err)
	}
	R := new(Point).ScalarBaseMult(k)
	c, err := constantTermChallenge(chainID, roundID, dealer, commitments, R)
	if err != nil {
		return nil, err
	}
	rBytes, err := R.Bytes()
	if err != nil {
		return nil, fmt.Errorf("p521: constant-term proof: %w", err)
	}
	z := new(Scalar).Add(k, new(Scalar).mul(c, secret))
	return append(rBytes, z.Bytes()...), nil
}

// VerifyConstantTermProof checks a proof from GenerateConstantTermProof:
// [z]G' == R + [c]C_0 for the same chain, round, dealer and commitments.
func VerifyConstantTermProof(
	proof []byte,
	chainID string,
	roundID []byte,
	dealer string,
	commitments [][]byte,
) error {
	if len(proof) != constantTermProofSize {
		return fmt.Errorf("p521: constant-term proof: expected %d bytes, got %d", constantTermProofSize, len(proof))
	}
	constant, err := constantTermPoint(commitments)
	if err != nil {
		return err
	}
	R, err := new(Point).SetBytes(proof[:PointSize])
	if err != nil {
		return fmt.Errorf("p521: constant-term proof: nonce point: %w", err)
	}
	z, err := new(Scalar).SetBytes(proof[PointSize:])
	if err != nil {
		return fmt.Errorf("p521: constant-term proof: response: %w", err)
	}
	c, err := constantTermChallenge(chainID, roundID, dealer, commitments, R)
	if err != nil {
		return err
	}
	rhs := new(Point).ScalarMult(c, constant)
	if new(Point).ScalarBaseMult(z).Equal(rhs.Add(R, rhs)) != 1 {
		return errors.New("p521: constant-term proof: verification failed")
	}
	return nil
}

// constantTermPoint decodes C_0 from the encoded commitment vector.
func constantTermPoint(commitments [][]byte) (*Point, error) {
	if len(commitments) == 0 {
		return nil, errors.New("p521: constant-term proof: empty commitment vector")
	}
	p, err := new(Point).SetBytes(commitments[0])
	if err != nil {
		return nil, fmt.Errorf("p521: constant-term proof: constant commitment: %w", err)
	}
	return p, nil
}

// constantTermChallenge computes c = LE(BLAKE2b-512(LP(tag) || LP(chainID) ||
// LP(roundID) || LP(dealer) || G' || u32le(count) || LP(C_0) .. LP(C_t-1) || R)).
func constantTermChallenge(chainID string, roundID []byte, dealer string, commitments [][]byte, R *Point) (*Scalar, error) {
	h := newTranscript(constantTermProofTag)
	writeLP(h, []byte(chainID))
	writeLP(h, roundID)
	writeLP(h, []byte(dealer))
	h.Write(generatorBytes)
	var count [4]byte
	binary.LittleEndian.PutUint32(count[:], uint32(len(commitments)))
	h.Write(count[:])
	for _, c := range commitments {
		writeLP(h, c)
	}
	if err := writePoints(h, R); err != nil {
		return nil, fmt.Errorf("p521: constant-term proof: %w", err)
	}
	return challengeScalar(h), nil
}
