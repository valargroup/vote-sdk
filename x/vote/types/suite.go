package types

import (
	"encoding/binary"
	"fmt"

	"golang.org/x/crypto/blake2b"

	"github.com/valargroup/vote-sdk/crypto/p521"
)

// Crypto suites. A round's suite is fixed when its creation executes and
// every later message for the round is checked against it.
const (
	// CryptoSuitePallas (suite 0) encrypts shares with ElGamal on Pallas. It
	// is historical: an absent crypto_suite field means suite 0.
	CryptoSuitePallas uint32 = 0
	// CryptoSuiteP521 (suite 1) commits to shares on Pallas and encrypts them
	// with ElGamal on P-521, tied together by a bridge proof.
	CryptoSuiteP521 uint32 = 1
)

// Suite 1 wire sizes (voting-circuits docs/suite1.md).
const (
	P521CiphertextSize  = p521.CiphertextSize
	ShareCommitmentSize = 32
	BridgeProofSize     = 144
	EaPkDigestSize      = 32
)

// eaPkDigestTag is the LP-framed tag of the suite 1 ea_pk digest.
const eaPkDigestTag = "ShieldedVote-eapk-v1"

// validateCryptoSuite rejects suites this chain does not know.
func validateCryptoSuite(suite uint32) error {
	if suite != CryptoSuitePallas && suite != CryptoSuiteP521 {
		return fmt.Errorf("%w: unknown crypto_suite %d", ErrInvalidField, suite)
	}
	return nil
}

// EaPkDigest returns the suite 1 cast binding of a round key (voting-circuits
// docs/suite1.md, section 3):
// BLAKE2b-256(LP("ShieldedVote-eapk-v1") || u32le(1) || ea_pk).
func EaPkDigest(eaPk []byte) []byte {
	h, _ := blake2b.New256(nil)
	var u32 [4]byte
	binary.LittleEndian.PutUint32(u32[:], uint32(len(eaPkDigestTag)))
	h.Write(u32[:])
	h.Write([]byte(eaPkDigestTag))
	binary.LittleEndian.PutUint32(u32[:], CryptoSuiteP521)
	h.Write(u32[:])
	h.Write(eaPk)
	return h.Sum(nil)
}
