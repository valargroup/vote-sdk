package types

import (
	"fmt"

	errorsmod "cosmossdk.io/errors"
)

const (
	// ModuleName defines the module name.
	ModuleName = "vote"

	// StoreKey defines the primary module store key.
	StoreKey = ModuleName

	// RouterKey defines the module's message routing key.
	RouterKey = ModuleName

	// VoteFundingModuleName is the module account that holds native tokens for
	// coordinator-approved funding sends.
	VoteFundingModuleName = "vote_funding"
)

// DefaultContributionTimeout is the REGISTERING phase timeout in seconds (10 minutes).
// If not all validators have contributed by this deadline, EndBlocker clears
// contributions and restarts REGISTERING with a fresh timeout.
const DefaultContributionTimeout uint64 = 600

// DefaultDealTimeout is the ceremony deal/ack phase timeout in seconds (10 minutes).
const DefaultDealTimeout uint64 = 600

// DefaultTallyTimeout is the tally phase timeout in seconds (6 hours).
// If a round remains in TALLYING longer than this, EndBlock finalizes it
// with tally_timed_out=true and empty results to prevent permanent liveness loss.
const DefaultTallyTimeout uint64 = 21600

// TallyBSGSBound is the exclusive upper bound for totals recoverable by the
// default baby-step giant-step table used by threshold tally proposers.
const TallyBSGSBound uint64 = 1 << 28

// RoundIDLen is the fixed byte-length of a VoteRoundId (SHA-256 digest).
const RoundIDLen = 32

// MinProposalID is the minimum valid proposal ID (1-indexed).
// Bit 0 of the circuit's proposal_authority bitmask is reserved as a
// sentinel (rejected by the non-zero gate), so valid IDs start at 1.
const MinProposalID = 1

// MaxProposals is the maximum number of proposals per voting round.
// The circuit's proposal_authority bitmask is 51 bits with bit 0 reserved
// as a sentinel (rejected by the non-zero gate), leaving bits 1-50 usable.
const MaxProposals = 50

// VoteCommitmentShareCount is the fixed number of encrypted shares in a vote
// commitment. It is independent of the number of proposals in a round.
const VoteCommitmentShareCount = 16

// MaxShareIndex is the largest valid zero-based encrypted-share index.
const MaxShareIndex = VoteCommitmentShareCount - 1

// MinVoteOptions is the minimum number of options per proposal.
const MinVoteOptions = 2

// MaxVoteOptions is the maximum number of options per proposal.
// This is SDK/chain policy; the circuit commits vote_decision as a field
// element and does not enforce this bound.
const MaxVoteOptions = 8

// MaxProofSize is the maximum allowed byte length for a Halo2 ZKP.
// Measured proof sizes (CircuitCost / FFI round-trip):
//
//	Delegation  (ZKP #1, K=12): 11,328 bytes
//	Vote Commit (ZKP #2, K=11): 11,040 bytes
//	Share Reveal(ZKP #3, K=10):  4,992 bytes
//
// The proof generation FFI uses a matching 15 KiB output buffer. Enforced in
// ValidateBasic to reject oversized payloads before they reach the FFI.
const MaxProofSize = 15 * 1024

// MaxTreePosition is the largest valid commitment tree leaf index.
// The tree uses zero-based uint32 leaf addressing (depth-24 Poseidon Merkle tree),
// so valid positions are 0..2^32-1. Appends stop at ProxyMaxTreePosition
// once proxy delegation is enabled.
const MaxTreePosition = (1 << 32) - 1

// MaxCommitmentLeavesPerResponse caps paginated CommitmentLeaves responses.
// A single block with more leaves than this cap is still returned atomically.
const MaxCommitmentLeavesPerResponse uint64 = 5000

// MaxEndorserIDLen bounds human-readable endorser identifiers stored in KV keys.
const MaxEndorserIDLen = 64

// Session creation field names — used in the HTTP API response, CLI input
// parsing, and structured logging. Single source of truth for the JSON keys
// of hex-encoded fields in MsgCreateVotingSession.
const (
	SessionKeyNcRoot           = "nc_root"
	SessionKeyNullifierImtRoot = "nullifier_imt_root"
	SessionKeyBlockhash        = "snapshot_blockhash"
	SessionKeyProposalsHash    = "proposals_hash"
)

// NullifierType distinguishes the independent nullifier sets per voting round.
type NullifierType byte

const (
	// NullifierTypeGov identifies governance nullifiers recorded by MsgDelegateVote.
	NullifierTypeGov NullifierType = 0x00
	// NullifierTypeVoteAuthorityNote identifies vote-authority-note nullifiers recorded by MsgCastVote.
	NullifierTypeVoteAuthorityNote NullifierType = 0x01
	// NullifierTypeShare identifies share nullifiers recorded by MsgRevealShare.
	NullifierTypeShare NullifierType = 0x02
	// NullifierTypeProxySlot identifies DC slot nullifiers recorded by
	// MsgProxyDelegationBatch (docs/proxy-delegation/contracts-v1.md §3.2).
	NullifierTypeProxySlot NullifierType = 0x03
)

// KV store key prefixes for the vote module.
var (
	// NullifierPrefix stores spent nullifiers, scoped by type and round:
	//   0x01 || type_byte || round_id (32 bytes) || nullifier_bytes -> []byte{1}
	NullifierPrefix = []byte{0x01}

	// CommitmentLeafPrefix stores append-only commitment tree entries: 0x02 || big-endian uint64 index -> commitment_bytes
	CommitmentLeafPrefix = []byte{0x02}

	// CommitmentRootByHeightPrefix stores commitment tree roots indexed by block height: 0x03 || big-endian uint64 height -> root_bytes
	CommitmentRootByHeightPrefix = []byte{0x03}

	// VoteRoundPrefix stores vote round data: 0x04 || round_id -> VoteRound (protobuf)
	VoteRoundPrefix = []byte{0x04}

	// TallyPrefix stores vote tally accumulators: 0x05 || round_id || big-endian uint32 proposal_id || big-endian uint32 decision -> big-endian uint64 amount
	TallyPrefix = []byte{0x05}

	// TreeStateKey stores the current commitment tree state (next_index, etc.): single key
	TreeStateKey = []byte{0x06}

	// TallyResultPrefix stores finalized tally results: 0x07 || round_id || big-endian uint32 proposal_id || big-endian uint32 decision -> TallyResult (protobuf)
	TallyResultPrefix = []byte{0x07}

	// BlockLeafIndexPrefix maps block heights to the range of commitment leaves
	// appended during that block: 0x08 || big-endian uint64 height -> (start_index uint64 BE, count uint64 BE)
	// Written by EndBlocker when tree root changes. Used by the CommitmentLeaves query.
	BlockLeafIndexPrefix = []byte{0x08}

	// VoteManagerSetKey stores the coordinator policy under a single KV entry: VoteManagerSet (protobuf).
	VoteManagerSetKey = []byte{0x0A}

	// ShareCountPrefix stores share reveal counts per (round, proposal, decision):
	//   0x0B || round_id || big-endian uint32 proposal_id || big-endian uint32 decision -> uint64 BE
	ShareCountPrefix = []byte{0x0B}

	// PallasKeyPrefix stores the global Pallas PK registry (decoupled from ceremony):
	//   0x0C || valoper_address_bytes -> ValidatorPallasKey (protobuf)
	PallasKeyPrefix = []byte{0x0C}

	// CeremonyStateKey stores the singleton ceremony state: single key -> CeremonyState (protobuf)
	CeremonyStateKey = []byte{0x0E}

	// ShardPrefix stores vote commitment tree shards persisted by EndBlocker:
	//   0x0F || uint64 BE shard_index -> shard blob (WorkingSetShardStore format)
	ShardPrefix = []byte{0x0F}

	// ShardCapKey stores the vote commitment tree cap (nodes above shard level):
	//   single key -> cap blob (WorkingSetShardStore format)
	ShardCapKey = []byte{0x10}

	// ShardCheckpointPrefix stores per-block tree checkpoints:
	//   0x11 || uint32 BE checkpoint_id -> checkpoint blob (WorkingSetShardStore format)
	ShardCheckpointPrefix = []byte{0x11}

	// PartialDecryptionPrefix stores per-validator partial decryptions during the
	// TALLYING phase of a threshold-mode voting round:
	//   0x12 || round_id (32 bytes) || uint32 BE validator_index || uint32 BE proposal_id || uint32 BE vote_decision
	//   -> PartialDecryptionEntry (protobuf)
	//
	// Prefix scans:
	//   0x12 || round_id                                   — all partials for a round
	//   0x12 || round_id || uint32 BE validator_index      — all entries from one validator
	PartialDecryptionPrefix = []byte{0x12}

	// MinCeremonyValidatorsKey stores the minimum number of eligible validators
	// required to create a voting session: single key -> uint32 big-endian.
	MinCeremonyValidatorsKey = []byte{0x13}

	// PallasKeyReverseLookupPrefix is a reverse index from compressed Pallas PK
	// bytes to the validator address that registered it. Enforces cross-validator
	// PK uniqueness — two validators cannot register the same public key.
	//   0x15 || pk_bytes -> valoper_address_bytes
	PallasKeyReverseLookupPrefix = []byte{0x15}

	// RoundTreePrefix scopes all commitment-tree KV entries to a specific
	// voting round. Per-round keys have the form:
	//   0x14 || round_id (32 bytes) || <inner key>
	// where <inner key> is one of the tree-internal prefixes (0x02, 0x03,
	// 0x06, 0x08). Shard/cap/checkpoint keys (0x0F, 0x10, 0x11) are scoped
	// transparently by the KvStoreProxy prefix on the Rust side.
	RoundTreePrefix = []byte{0x14}

	// EndorserAddressPrefix stores the current endorser mapping:
	//   0x16 || endorser_id_bytes -> canonical bech32 address bytes
	EndorserAddressPrefix = []byte{0x16}

	// EndorsedRoundPrefix stores append-only round endorsements:
	//   0x17 || endorser_id_bytes || 0x00 || round_id (32 bytes) -> []byte{1}
	EndorsedRoundPrefix = []byte{0x17}

	// CoordinatorActionPrefix stores threshold-gated coordinator actions:
	//   0x18 || big-endian uint64 action_id -> CoordinatorAction (protobuf)
	CoordinatorActionPrefix = []byte{0x18}

	// NextCoordinatorActionIDKey stores the next allocated coordinator action ID:
	//   single key -> big-endian uint64. IDs start at 1.
	NextCoordinatorActionIDKey = []byte{0x19}

	// ProxyDelegateEntryPrefix stores proxy delegate entries
	// (docs/proxy-delegation/contracts-v1.md §3.2):
	//   0x1A 0x01 || big-endian uint32 delegate_index -> ProxyDelegateEntry (deterministic protobuf)
	// Under 0x1A, sub-prefix 0x05 and those from 0x07 stay unused.
	ProxyDelegateEntryPrefix = []byte{0x1A, 0x01}

	// ProxyDelegateAddressPrefix records the live entry of each account
	// address, written at register and deleted at retire:
	//   0x1A 0x02 || address (20 bytes) -> big-endian uint32 delegate_index
	ProxyDelegateAddressPrefix = []byte{0x1A, 0x02}

	// ProxyDelegateHandlePrefix records the live entry of each handle,
	// written at register and deleted at retire:
	//   0x1A 0x03 || handle -> big-endian uint32 delegate_index
	ProxyDelegateHandlePrefix = []byte{0x1A, 0x03}

	// ProxyNextDelegateIndexKey stores the next delegate index to assign:
	//   single key -> big-endian uint32. Absent reads as 1; index 0 is never assigned.
	ProxyNextDelegateIndexKey = []byte{0x1A, 0x04}

	// ProxyDelegationParamsKey stores the proxy delegation params:
	//   single key -> ProxyDelegationParams. Absent reads as the zero value.
	ProxyDelegationParamsKey = []byte{0x1A, 0x06}

	// DelegateBallotPrefix stores delegate ballots, at most one per round and
	// delegate and never overwritten:
	//   0x1B || round_id (32 bytes) || big-endian uint32 delegate_index -> DelegateBallotRecord
	DelegateBallotPrefix = []byte{0x1B}
)

// NullifierKey returns the store key for a nullifier scoped by type and round.
// Format: 0x01 || type_byte || round_id (32 B) || nullifier_bytes
func NullifierKey(nfType NullifierType, roundID, nullifier []byte) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(NullifierPrefix)+1+RoundIDLen+len(nullifier))
	key = append(key, NullifierPrefix...)
	key = append(key, byte(nfType))
	key = append(key, roundID...)
	key = append(key, nullifier...)
	return key, nil
}

// NullifierPrefixForRound returns the KV prefix for all nullifiers of a given
// type within a specific round. Useful for prefix iteration (e.g., genesis export).
// Format: 0x01 || type_byte || round_id (32 B)
func NullifierPrefixForRound(nfType NullifierType, roundID []byte) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(NullifierPrefix)+1+RoundIDLen)
	key = append(key, NullifierPrefix...)
	key = append(key, byte(nfType))
	key = append(key, roundID...)
	return key, nil
}

// RoundTreeKey returns the per-round tree key prefix: 0x14 || round_id.
// All commitment-tree KV entries for a round live under this prefix.
func RoundTreeKey(roundID []byte) []byte {
	key := make([]byte, len(RoundTreePrefix)+len(roundID))
	copy(key, RoundTreePrefix)
	copy(key[len(RoundTreePrefix):], roundID)
	return key
}

// CoordinatorActionKey returns the store key for a coordinator action.
func CoordinatorActionKey(actionID uint64) []byte {
	key := make([]byte, len(CoordinatorActionPrefix)+8)
	copy(key, CoordinatorActionPrefix)
	putUint64BE(key[len(CoordinatorActionPrefix):], actionID)
	return key
}

// ProxyDelegateEntryKey returns the store key for proxy delegate entry d.
// Format: 0x1A 0x01 || big-endian uint32 d
func ProxyDelegateEntryKey(delegateIndex uint32) []byte {
	key := make([]byte, 0, len(ProxyDelegateEntryPrefix)+4)
	key = append(key, ProxyDelegateEntryPrefix...)
	return appendUint32BE(key, delegateIndex)
}

// ProxyDelegateAddressKey returns the store key that records the live entry
// of an account address. An address that is not 20 bytes is ErrInvalidField.
// Format: 0x1A 0x02 || address (20 B)
func ProxyDelegateAddressKey(address []byte) ([]byte, error) {
	if len(address) != DelegateAddressLen {
		return nil, errorsmod.Wrapf(ErrInvalidField, "address must be %d bytes, got %d", DelegateAddressLen, len(address))
	}
	key := make([]byte, 0, len(ProxyDelegateAddressPrefix)+DelegateAddressLen)
	key = append(key, ProxyDelegateAddressPrefix...)
	return append(key, address...), nil
}

// ProxyDelegateHandleKey returns the store key that records the live entry of
// a canonical handle.
// Format: 0x1A 0x03 || handle
func ProxyDelegateHandleKey(handle string) []byte {
	key := make([]byte, 0, len(ProxyDelegateHandlePrefix)+len(handle))
	key = append(key, ProxyDelegateHandlePrefix...)
	return append(key, handle...)
}

// DelegateBallotKey returns the store key for delegate d's ballot in a round.
// Format: 0x1B || round_id (32 B) || big-endian uint32 d
func DelegateBallotKey(roundID []byte, delegateIndex uint32) ([]byte, error) {
	prefix, err := DelegateBallotPrefixForRound(roundID)
	if err != nil {
		return nil, err
	}
	return appendUint32BE(prefix, delegateIndex), nil
}

// DelegateBallotPrefixForRound returns the prefix of a round's delegate
// ballots, which iterate in ascending delegate index order.
// Format: 0x1B || round_id (32 B)
func DelegateBallotPrefixForRound(roundID []byte) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(DelegateBallotPrefix)+RoundIDLen+4)
	key = append(key, DelegateBallotPrefix...)
	return append(key, roundID...), nil
}

// CommitmentLeafKey returns the store key for a commitment tree leaf scoped to a round.
// Format: 0x14 || round_id || 0x02 || big-endian uint64 index
func CommitmentLeafKey(roundID []byte, index uint64) []byte {
	rk := RoundTreeKey(roundID)
	key := make([]byte, len(rk)+len(CommitmentLeafPrefix)+8)
	copy(key, rk)
	copy(key[len(rk):], CommitmentLeafPrefix)
	putUint64BE(key[len(rk)+len(CommitmentLeafPrefix):], index)
	return key
}

// CommitmentLeafPrefixForRound returns the prefix for iterating all leaves in a round.
// Format: 0x14 || round_id || 0x02
func CommitmentLeafPrefixForRound(roundID []byte) []byte {
	rk := RoundTreeKey(roundID)
	key := make([]byte, len(rk)+len(CommitmentLeafPrefix))
	copy(key, rk)
	copy(key[len(rk):], CommitmentLeafPrefix)
	return key
}

// CommitmentRootKey returns the store key for a commitment tree root scoped to a round.
// Format: 0x14 || round_id || 0x03 || big-endian uint64 height
func CommitmentRootKey(roundID []byte, height uint64) []byte {
	rk := RoundTreeKey(roundID)
	key := make([]byte, len(rk)+len(CommitmentRootByHeightPrefix)+8)
	copy(key, rk)
	copy(key[len(rk):], CommitmentRootByHeightPrefix)
	putUint64BE(key[len(rk)+len(CommitmentRootByHeightPrefix):], height)
	return key
}

// CommitmentRootPrefixForRound returns the prefix for iterating all roots in a round.
// Format: 0x14 || round_id || 0x03
func CommitmentRootPrefixForRound(roundID []byte) []byte {
	rk := RoundTreeKey(roundID)
	key := make([]byte, len(rk)+len(CommitmentRootByHeightPrefix))
	copy(key, rk)
	copy(key[len(rk):], CommitmentRootByHeightPrefix)
	return key
}

// RoundTreeStateKey returns the store key for per-round tree state.
// Format: 0x14 || round_id || 0x06
func RoundTreeStateKey(roundID []byte) []byte {
	rk := RoundTreeKey(roundID)
	key := make([]byte, len(rk)+len(TreeStateKey))
	copy(key, rk)
	copy(key[len(rk):], TreeStateKey)
	return key
}

// VoteRoundKey returns the store key for a vote round.
func VoteRoundKey(roundID []byte) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(VoteRoundPrefix)+RoundIDLen)
	key = append(key, VoteRoundPrefix...)
	key = append(key, roundID...)
	return key, nil
}

// TallyKey returns the store key for a tally accumulator entry.
func TallyKey(roundID []byte, proposalID uint32, decision uint32) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(TallyPrefix)+RoundIDLen+4+4)
	key = append(key, TallyPrefix...)
	key = append(key, roundID...)
	key = appendUint32BE(key, proposalID)
	key = appendUint32BE(key, decision)
	return key, nil
}

// TallyPrefixForProposal returns the KV prefix for all tally entries
// of a given (round_id, proposal_id) pair. Used for prefix iteration
// to collect all vote decisions for a proposal.
func TallyPrefixForProposal(roundID []byte, proposalID uint32) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(TallyPrefix)+RoundIDLen+4)
	key = append(key, TallyPrefix...)
	key = append(key, roundID...)
	key = appendUint32BE(key, proposalID)
	return key, nil
}

// PrefixEndBytes returns the exclusive end key for prefix iteration.
// It increments the last byte of the prefix, handling overflow by
// truncating trailing 0xFF bytes.
func PrefixEndBytes(prefix []byte) []byte {
	if len(prefix) == 0 {
		return nil
	}
	end := make([]byte, len(prefix))
	copy(end, prefix)
	for i := len(end) - 1; i >= 0; i-- {
		end[i]++
		if end[i] != 0 {
			return end[:i+1]
		}
	}
	return nil // overflow: prefix is all 0xFF
}

// getUint64BE reads a uint64 from big-endian bytes.
func getUint64BE(b []byte) uint64 {
	return uint64(b[0])<<56 | uint64(b[1])<<48 | uint64(b[2])<<40 | uint64(b[3])<<32 |
		uint64(b[4])<<24 | uint64(b[5])<<16 | uint64(b[6])<<8 | uint64(b[7])
}

// putUint64BE writes a uint64 in big-endian byte order.
func putUint64BE(b []byte, v uint64) {
	b[0] = byte(v >> 56)
	b[1] = byte(v >> 48)
	b[2] = byte(v >> 40)
	b[3] = byte(v >> 32)
	b[4] = byte(v >> 24)
	b[5] = byte(v >> 16)
	b[6] = byte(v >> 8)
	b[7] = byte(v)
}

// appendUint32BE appends a uint32 in big-endian byte order.
func appendUint32BE(b []byte, v uint32) []byte {
	return append(b, byte(v>>24), byte(v>>16), byte(v>>8), byte(v))
}

// putUint32BE writes a uint32 in big-endian byte order.
func putUint32BE(b []byte, v uint32) {
	b[0] = byte(v >> 24)
	b[1] = byte(v >> 16)
	b[2] = byte(v >> 8)
	b[3] = byte(v)
}

// getUint32BE reads a uint32 from big-endian bytes.
func getUint32BE(b []byte) uint32 {
	return uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
}

// ErrInvalidRoundIDLen is returned when a roundID is not exactly RoundIDLen bytes.
var ErrInvalidRoundIDLen = fmt.Errorf("vote/types: roundID must be exactly %d bytes", RoundIDLen)

// ValidateRoundID returns an error if id is not exactly RoundIDLen bytes.
func ValidateRoundID(id []byte) error {
	if len(id) != RoundIDLen {
		return ErrInvalidRoundIDLen
	}
	return nil
}

// ValidateEndorserID accepts stable, URL/path-friendly identifiers such as "zodl".
func ValidateEndorserID(id string) error {
	if len(id) == 0 {
		return fmt.Errorf("%w: endorser_id cannot be empty", ErrInvalidEndorserID)
	}
	if len(id) > MaxEndorserIDLen {
		return fmt.Errorf("%w: endorser_id length %d exceeds max %d", ErrInvalidEndorserID, len(id), MaxEndorserIDLen)
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') || c == '-' {
			continue
		}
		return fmt.Errorf("%w: endorser_id may contain only lowercase letters, digits, and hyphen", ErrInvalidEndorserID)
	}
	return nil
}

// EndorserAddressKey returns the store key for an endorser_id -> address mapping.
func EndorserAddressKey(endorserID string) ([]byte, error) {
	if err := ValidateEndorserID(endorserID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(EndorserAddressPrefix)+len(endorserID))
	key = append(key, EndorserAddressPrefix...)
	key = append(key, []byte(endorserID)...)
	return key, nil
}

// EndorsedRoundKey returns the store key for one endorser_id/round endorsement.
func EndorsedRoundKey(endorserID string, roundID []byte) ([]byte, error) {
	if err := ValidateEndorserID(endorserID); err != nil {
		return nil, err
	}
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(EndorsedRoundPrefix)+len(endorserID)+1+RoundIDLen)
	key = append(key, EndorsedRoundPrefix...)
	key = append(key, []byte(endorserID)...)
	key = append(key, 0x00)
	key = append(key, roundID...)
	return key, nil
}

// EndorsedRoundPrefixForID returns the prefix for all rounds endorsed by an endorser_id.
func EndorsedRoundPrefixForID(endorserID string) ([]byte, error) {
	if err := ValidateEndorserID(endorserID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(EndorsedRoundPrefix)+len(endorserID)+1)
	key = append(key, EndorsedRoundPrefix...)
	key = append(key, []byte(endorserID)...)
	key = append(key, 0x00)
	return key, nil
}

// BlockLeafIndexKey returns the store key for a block-to-leaf-index mapping scoped to a round.
// Format: 0x14 || round_id || 0x08 || big-endian uint64 height
func BlockLeafIndexKey(roundID []byte, height uint64) []byte {
	rk := RoundTreeKey(roundID)
	key := make([]byte, len(rk)+len(BlockLeafIndexPrefix)+8)
	copy(key, rk)
	copy(key[len(rk):], BlockLeafIndexPrefix)
	putUint64BE(key[len(rk)+len(BlockLeafIndexPrefix):], height)
	return key
}

// BlockLeafIndexPrefixForRound returns the prefix for iterating all block-leaf
// index entries in a round.
// Format: 0x14 || round_id || 0x08
func BlockLeafIndexPrefixForRound(roundID []byte) []byte {
	rk := RoundTreeKey(roundID)
	key := make([]byte, len(rk)+len(BlockLeafIndexPrefix))
	copy(key, rk)
	copy(key[len(rk):], BlockLeafIndexPrefix)
	return key
}

// TallyResultKey returns the store key for a finalized tally result.
// Format: 0x07 || round_id (32 B) || big-endian uint32 proposal_id || big-endian uint32 decision
func TallyResultKey(roundID []byte, proposalID uint32, decision uint32) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(TallyResultPrefix)+RoundIDLen+4+4)
	key = append(key, TallyResultPrefix...)
	key = append(key, roundID...)
	key = appendUint32BE(key, proposalID)
	key = appendUint32BE(key, decision)
	return key, nil
}

// ShareCountKey returns the store key for a share count entry.
// Format: 0x0B || round_id (32 B) || big-endian uint32 proposal_id || big-endian uint32 decision
func ShareCountKey(roundID []byte, proposalID uint32, decision uint32) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(ShareCountPrefix)+RoundIDLen+4+4)
	key = append(key, ShareCountPrefix...)
	key = append(key, roundID...)
	key = appendUint32BE(key, proposalID)
	key = appendUint32BE(key, decision)
	return key, nil
}

// PallasKeyKey returns the store key for a validator's Pallas PK in the global registry.
// Format: 0x0C || valoper_address_bytes
func PallasKeyKey(valoperAddr string) []byte {
	return append(PallasKeyPrefix, []byte(valoperAddr)...)
}

// PallasKeyReverseLookupKey returns the store key for the PK -> validator reverse index.
// Format: 0x15 || pk_bytes
func PallasKeyReverseLookupKey(pk []byte) []byte {
	key := make([]byte, len(PallasKeyReverseLookupPrefix)+len(pk))
	copy(key, PallasKeyReverseLookupPrefix)
	copy(key[len(PallasKeyReverseLookupPrefix):], pk)
	return key
}

// ShardKey returns the store key for a vote commitment tree shard.
// Format: 0x0F || uint64 BE shard_index
func ShardKey(index uint64) []byte {
	key := make([]byte, len(ShardPrefix)+8)
	copy(key, ShardPrefix)
	putUint64BE(key[len(ShardPrefix):], index)
	return key
}

// ShardIndexFromKey extracts the shard index from a ShardKey.
func ShardIndexFromKey(key []byte) uint64 {
	return getUint64BE(key[len(ShardPrefix):])
}

// ShardCheckpointKey returns the store key for a vote commitment tree checkpoint.
// Format: 0x11 || uint32 BE checkpoint_id
func ShardCheckpointKey(id uint32) []byte {
	key := make([]byte, len(ShardCheckpointPrefix)+4)
	copy(key, ShardCheckpointPrefix)
	putUint32BE(key[len(ShardCheckpointPrefix):], id)
	return key
}

// ShardCheckpointIDFromKey extracts the checkpoint ID from a ShardCheckpointKey.
func ShardCheckpointIDFromKey(key []byte) uint32 {
	return getUint32BE(key[len(ShardCheckpointPrefix):])
}

// PartialDecryptionKey returns the store key for one partial decryption entry.
// Format: 0x12 || round_id (32 B) || uint32 BE validator_index || uint32 BE proposal_id || uint32 BE vote_decision
func PartialDecryptionKey(roundID []byte, validatorIndex, proposalID, decision uint32) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(PartialDecryptionPrefix)+RoundIDLen+4+4+4)
	key = append(key, PartialDecryptionPrefix...)
	key = append(key, roundID...)
	key = appendUint32BE(key, validatorIndex)
	key = appendUint32BE(key, proposalID)
	key = appendUint32BE(key, decision)
	return key, nil
}

// PartialDecryptionPrefixForRound returns the KV prefix for all partial decryptions
// stored for a given round. Used to iterate all validators' entries for a round.
// Format: 0x12 || round_id (32 B)
func PartialDecryptionPrefixForRound(roundID []byte) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(PartialDecryptionPrefix)+RoundIDLen)
	key = append(key, PartialDecryptionPrefix...)
	key = append(key, roundID...)
	return key, nil
}

// PartialDecryptionPrefixForValidator returns the KV prefix for all partial decryptions
// from a specific validator within a round. Used to check whether a validator has
// already submitted and to retrieve all their entries.
// Format: 0x12 || round_id (32 B) || uint32 BE validator_index
func PartialDecryptionPrefixForValidator(roundID []byte, validatorIndex uint32) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(PartialDecryptionPrefix)+RoundIDLen+4)
	key = append(key, PartialDecryptionPrefix...)
	key = append(key, roundID...)
	key = appendUint32BE(key, validatorIndex)
	return key, nil
}

// TallyResultPrefixForRound returns the KV prefix for all tally results
// of a given round. Used for prefix iteration to collect all finalized results.
// Format: 0x07 || round_id (32 B)
func TallyResultPrefixForRound(roundID []byte) ([]byte, error) {
	if err := ValidateRoundID(roundID); err != nil {
		return nil, err
	}
	key := make([]byte, 0, len(TallyResultPrefix)+RoundIDLen)
	key = append(key, TallyResultPrefix...)
	key = append(key, roundID...)
	return key, nil
}
