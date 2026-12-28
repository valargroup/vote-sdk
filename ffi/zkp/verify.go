// Package zkp provides interfaces for zero-knowledge proof verification.
//
// The vote chain uses three distinct ZKP circuits (all based on Halo2):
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

// BonsaiDelegationInputs contains the public inputs for the Bonsai delegation proof.
// Each value is a canonical 32-byte little-endian Pallas Fp element.
type BonsaiDelegationInputs struct {
	VoteRoundId     []byte // The vote round this delegation belongs to
	AddressListRoot []byte // Root of the Bonsai address list from session state
	BonsaiNullifier []byte // Nullifier: one per address per round
	VanCmx          []byte // Vote authority note commitment
	MessageTag      []byte // Digest of the message that carries the proof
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

// Verifier defines the interface for zero-knowledge proof verification.
// Each method corresponds to one of the three ZKP circuits used in the voting protocol.
type Verifier interface {
	// VerifyDelegation verifies ZKP #1: delegation registration proof.
	VerifyDelegation(proof []byte, inputs DelegationInputs) error

	// VerifyBonsaiDelegation verifies a Bonsai delegation proof.
	VerifyBonsaiDelegation(proof []byte, inputs BonsaiDelegationInputs) error

	// VerifyVoteCommitment verifies ZKP #2: vote commitment proof.
	VerifyVoteCommitment(proof []byte, inputs VoteCommitmentInputs) error

	// VerifyVoteShare verifies ZKP #3: vote share reveal proof.
	VerifyVoteShare(proof []byte, inputs VoteShareInputs) error
}

// MockVerifier is a mock implementation that always returns nil (success).
// Used during development until a real Halo2 verifier is integrated.
type MockVerifier struct{}

// VerifyDelegation always returns nil.
func (MockVerifier) VerifyDelegation(proof []byte, inputs DelegationInputs) error {
	return nil
}

// VerifyBonsaiDelegation always returns nil.
func (MockVerifier) VerifyBonsaiDelegation(proof []byte, inputs BonsaiDelegationInputs) error {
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

// NewMockVerifier returns a new mock ZKP verifier.
func NewMockVerifier() Verifier {
	return MockVerifier{}
}
