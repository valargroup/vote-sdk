// Package zkp provides interfaces for zero-knowledge proof verification.
//
// The vote chain uses three distinct ZKP circuits (all based on Halo2), each
// with a suite 0 (Pallas tally) and a suite 1 (P-521 tally) version:
//   - ZKP #1 (Delegation): Proves valid delegation registration from a keystone-signed action.
//   - ZKP #2 (Vote Commitment): Proves valid vote commitment creation.
//   - ZKP #3 (Vote Share): Proves valid vote share reveal.
//
// The current implementation is a mock that always succeeds; it will later be
// replaced by a CGo binding to the Halo2 Rust verifier.
package zkp

// DelegationInputs contains the public inputs for ZKP #1 (delegation registration).
type DelegationInputs struct {
	Rk                  []byte   // Randomized spend auth key (32 bytes)
	SignedNoteNullifier []byte   // Nullifier of the dummy signed note
	CmxNew              []byte   // Output note commitment
	VanCmx              []byte   // Vote authority note commitment
	GovNullifiers       [][]byte // Up to 5 governance nullifiers
	VoteRoundId         []byte   // The vote round this delegation belongs to
	NcRoot              []byte   // Note commitment tree root from session state
	NullifierImtRoot    []byte   // Nullifier IMT root from session state
}

// VoteCommitmentInputs contains the public inputs for ZKP #2 (vote commitment).
// Condition 4 (Spend Authority) adds r_vpk = vsk.ak + [alpha_v]*G; the FFI
// decompresses r_vpk to (x, y) for the circuit's public inputs.
type VoteCommitmentInputs struct {
	VanNullifier         []byte // Vote authority note nullifier
	RVpk                 []byte // 32-byte compressed Pallas point: randomized voting key (condition 4)
	VoteAuthorityNoteNew []byte // New vote authority note commitment
	VoteCommitment       []byte // The vote commitment
	// ProposalId is 1-indexed (matching on-chain proposal IDs). The circuit uses
	// this value as a bit-position in the 51-bit proposal_authority bitmask;
	// bit 0 is the sentinel and rejected by the circuit's non-zero gate.
	// Valid range: [1, 50].
	ProposalId       uint32
	VoteRoundId      []byte // The vote round
	AnchorHeight     uint64 // Commitment tree anchor height used by the proof
	VoteCommTreeRoot []byte // 32-byte Pallas Fp: tree root at AnchorHeight (from on-chain state)
	EaPk             []byte // 32-byte compressed Pallas point: election authority public key (from session)
}

// VoteShareInputs contains the public inputs for ZKP #3 (reveal vote share).
type VoteShareInputs struct {
	ShareNullifier   []byte // Share nullifier (prevents double-reveal)
	EncShare         []byte // 64 bytes: ElGamal ciphertext (encrypted vote share)
	ProposalId       uint32 // 1-indexed proposal ID (same convention as VoteCommitmentInputs)
	VoteDecision     uint32 // The vote choice (0-indexed into the proposal's options)
	VoteRoundId      []byte // The vote round
	AnchorHeight     uint64 // Commitment tree anchor height used by the proof
	VoteCommTreeRoot []byte // Vote commitment tree root at AnchorHeight (32 bytes)
}

// Suite1RevealInputs holds a suite 1 reveal's public data, shared by ZKP3'
// and the bridge proof. Every field comes from the reveal message or
// authenticated chain state.
type Suite1RevealInputs struct {
	ShareNullifier   []byte // 32 bytes; also the bridge statement's nullifier
	ShareCommitment  []byte // 32-byte compressed Pallas P
	Ciphertext       []byte // 134 bytes: A || B, each 67-byte SEC1 compressed P-521
	ProposalId       uint32
	VoteDecision     uint32
	VoteRoundId      []byte // 32 bytes
	VoteCommTreeRoot []byte // 32 bytes; ZKP3' only
	RoundKey         []byte // the round's 67-byte P-521 ea_pk; bridge only
}

// Verifier defines the interface for zero-knowledge proof verification.
// Each method corresponds to one of the ZKP circuits used in the voting
// protocol, or to the suite 1 bridge proof.
type Verifier interface {
	// VerifyDelegation verifies ZKP #1: delegation registration proof.
	VerifyDelegation(proof []byte, inputs DelegationInputs) error

	// VerifyVoteCommitment verifies ZKP #2: vote commitment proof.
	VerifyVoteCommitment(proof []byte, inputs VoteCommitmentInputs) error

	// VerifyVoteShare verifies ZKP #3: vote share reveal proof.
	VerifyVoteShare(proof []byte, inputs VoteShareInputs) error

	// VerifyVoteCommitmentSuite1 verifies ZKP2', the suite 1 vote proof.
	// It has no ea_pk input, so inputs.EaPk is ignored.
	VerifyVoteCommitmentSuite1(proof []byte, inputs VoteCommitmentInputs) error

	// VerifyVoteShareSuite1 verifies ZKP3', the suite 1 share reveal proof.
	VerifyVoteShareSuite1(proof []byte, inputs Suite1RevealInputs) error

	// VerifyBridge verifies the 144-byte suite 1 bridge proof tying the
	// revealed P to the ciphertext under the round key.
	VerifyBridge(proof []byte, inputs Suite1RevealInputs) error
}

// MockVerifier is a mock implementation that always returns nil (success).
// Used during development until a real Halo2 verifier is integrated.
type MockVerifier struct{}

// VerifyDelegation always returns nil.
func (MockVerifier) VerifyDelegation(proof []byte, inputs DelegationInputs) error {
	return nil
}

// VerifyVoteCommitment always returns nil.
func (MockVerifier) VerifyVoteCommitment(proof []byte, inputs VoteCommitmentInputs) error {
	return nil
}

// VerifyVoteShare always returns nil.
func (MockVerifier) VerifyVoteShare(proof []byte, inputs VoteShareInputs) error {
	return nil
}

// VerifyVoteCommitmentSuite1 always returns nil.
func (MockVerifier) VerifyVoteCommitmentSuite1(proof []byte, inputs VoteCommitmentInputs) error {
	return nil
}

// VerifyVoteShareSuite1 always returns nil.
func (MockVerifier) VerifyVoteShareSuite1(proof []byte, inputs Suite1RevealInputs) error {
	return nil
}

// VerifyBridge always returns nil.
func (MockVerifier) VerifyBridge(proof []byte, inputs Suite1RevealInputs) error {
	return nil
}

// NewMockVerifier returns a new mock ZKP verifier.
func NewMockVerifier() Verifier {
	return MockVerifier{}
}
