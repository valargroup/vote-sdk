// Package helper implements the share processing pipeline that receives
// encrypted voting shares from wallets, waits until each effective submit_at,
// generates ZKP 3 proofs, and submits MsgRevealShare to the chain.
//
// This package runs inside the svoted binary, reading commitment tree
// leaves directly from the vote keeper's KV store.
package helper

import (
	"github.com/valargroup/vote-sdk/ffi/zkp"
	votetypes "github.com/valargroup/vote-sdk/x/vote/types"
)

// Config holds the helper server configuration, read from app.toml [helper].
type Config struct {
	// Disable turns off the helper server entirely.
	Disable bool `mapstructure:"disable"`

	// APIToken protects POST /shielded-vote/v1/shares when set (checked via X-Helper-Token).
	APIToken string `mapstructure:"api_token"`

	// ExposeQueueStatus enables the benchmark-only GET /shielded-vote/v1/queue-status
	// endpoint. Keep this off by default to avoid exposing per-round queue
	// counts to observers.
	ExposeQueueStatus bool `mapstructure:"expose_queue_status"`

	// ExposeQueueSummary enables the public, coarse GET
	// /shielded-vote/v1/queue-summary/{round_id} endpoint.
	ExposeQueueSummary bool `mapstructure:"expose_queue_summary"`

	// DBPath is the path to the SQLite database file. Use ":memory:" for testing.
	DBPath string `mapstructure:"db_path"`

	// ChainAPIPort is the port of the chain's REST API (localhost).
	// Used for submitting MsgRevealShare via POST. Defaults to 1317 — the
	// standard Cosmos SDK [api] address port that svoted serves. Setting
	// this to a port where no server listens leaves shares pending with
	// repeated connection refused warnings while the helper keeps accepting
	// new shares. If it is not fixed before the voting window closes, reveals
	// can miss the chain and surface to voters as zero-value tallies.
	ChainAPIPort int `mapstructure:"chain_api_port"`

	// MaxConcurrentProofs limits concurrent proof generation goroutines. The
	// command config layer populates it only from the v3 key and intentionally
	// ignores both legacy keys during the two-worker cutover.
	MaxConcurrentProofs int `mapstructure:"max_concurrent_proofs_v3"`

	// SentryDSN is the Sentry DSN for error tracking. When empty, Sentry is
	// disabled. Can also be set via the SENTRY_DSN environment variable at
	// runtime (app.toml takes precedence if set).
	SentryDSN string `mapstructure:"sentry_dsn"`
}

// DefaultConfig returns the default helper configuration.
func DefaultConfig() Config {
	return Config{
		Disable:             false,
		APIToken:            "",
		ExposeQueueStatus:   false,
		ExposeQueueSummary:  true,
		DBPath:              "",
		ChainAPIPort:        1317,
		MaxConcurrentProofs: 2,
	}
}

// RoundInfo is the helper metadata needed for scheduling and coarse queue
// summaries. Times are unix seconds.
type RoundInfo struct {
	CreatedAtTime uint64
	VoteEndTime   uint64
}

// RoundInfoFetcher queries the chain for vote round metadata.
type RoundInfoFetcher func(roundID string) (RoundInfo, error)

// RoundStatusChecker returns true if the round is still accepting shares
// (i.e., status == ACTIVE). Used by the processor to skip shares for rounds
// that have transitioned to TALLYING or beyond, avoiding wasted ZKP computation.
type RoundStatusChecker func(roundID string) (isActive bool, err error)

// RoundClosureChecker confirms from committed chain state that a round can no
// longer accept shares. Missing rounds and unavailable state must return errors.
type RoundClosureChecker func(roundID string) (isClosed bool, err error)

// ShareChoiceValidator checks that a proposal and vote decision exist in the
// authenticated configuration for a voting round.
type ShareChoiceValidator func(roundID string, proposalID, voteDecision uint32) error

// ShareNullifierChecker reports whether a share nullifier is recorded on-chain
// for the given voting round (hex-encoded 32-byte round id). Used by the
// share-status endpoint to confirm MsgRevealShare acceptance without exposing
// a public chain query API to wallets.
type ShareNullifierChecker func(roundIDHex string, shareNullifier []byte) (bool, error)

// VCHashFunc computes the vote commitment Poseidon hash. The implementation
// is provided by the votecommitment CGo package but abstracted here so the
// helper package doesn't depend on the Rust FFI library directly.
type VCHashFunc func(roundID, sharesHash [32]byte, proposalID, voteDecision uint32) ([32]byte, error)

// SharePayloadValidator checks the commitment relationships in a submitted
// share. A false result with no error means the payload is inconsistent.
type SharePayloadValidator func(
	sharesHash [32]byte,
	shareComms [votetypes.VoteCommitmentShareCount][32]byte,
	primaryBlind [32]byte,
	encC1 [32]byte,
	encC2 [32]byte,
	shareIndex uint32,
) (bool, error)

// ShareNullifierHashFunc computes the share nullifier from the vote commitment,
// share index, and per-share primary blind before generating ZKP 3.
type ShareNullifierHashFunc func(voteCommitment [32]byte, shareIndex uint32, primaryBlind [32]byte) ([32]byte, error)

// EncryptedShareWire is the wire format for an encrypted ElGamal share component.
type EncryptedShareWire struct {
	C1         string `json:"c1"`          // base64, 32 bytes
	C2         string `json:"c2"`          // base64, 32 bytes
	ShareIndex uint32 `json:"share_index"` // 0..15
}

// P521ShareWire is a suite 1 share in wire v2: the selected share's Pallas
// commitment P, its P-521 ciphertext and the bridge proof tying them. It
// never carries rho, r or the plaintext value.
type P521ShareWire struct {
	ShareIndex  uint32 `json:"share_index"`  // 0..15
	Commitment  string `json:"commitment"`   // base64, 32 bytes (compressed Pallas P)
	Ciphertext  string `json:"ciphertext"`   // base64, 134 bytes (A || B)
	BridgeProof string `json:"bridge_proof"` // base64, 144 bytes
}

// SharePayload is the wire format sent by wallets to the helper server.
// Suite 0 rounds take enc_share; suite 1 rounds take p521_share (wire v2)
// and no enc_share. After intake validation a suite 1 payload's
// EncShare.ShareIndex holds the share index, which keys the queue.
type SharePayload struct {
	SharesHash   string             `json:"shares_hash"`          // base64, 32 bytes
	ProposalID   uint32             `json:"proposal_id"`          // proposal being voted on
	VoteDecision uint32             `json:"vote_decision"`        // 0=support, 1=oppose, 2=skip
	EncShare     EncryptedShareWire `json:"enc_share"`            // the suite 0 share to relay
	P521Share    *P521ShareWire     `json:"p521_share,omitempty"` // the suite 1 share to relay
	TreePosition uint64             `json:"tree_position"`        // VC leaf index
	VoteRoundID  string             `json:"vote_round_id"`        // hex, 32 bytes
	ShareComms   []string           `json:"share_comms"`          // base64, 16 × 32-byte Poseidon commitments
	PrimaryBlind string             `json:"primary_blind"`        // base64, 32 bytes
	SubmitAt     uint64             `json:"submit_at"`            // unix seconds; 0 = immediate (last-moment)
}

// ShareState represents the processing state of a queued share.
type ShareState int

const (
	ShareStateReceived ShareState = 0 // waiting for submit_at
	// ShareStateWitnessed is retained for compatibility with older helper DBs.
	// Current workers keep ownership in memory while the durable row remains Received.
	ShareStateWitnessed ShareState = 1
	ShareStateSubmitted ShareState = 2 // submitted to chain
	ShareStateFailed    ShareState = 3 // permanently failed
)

// QueuedShare is a share payload with processing metadata.
type QueuedShare struct {
	retryState  string // persisted retry inputs and progress
	attemptID   uint64 // process-local ownership generation
	Payload     SharePayload
	State       ShareState
	Attempts    int
	VoteEndTime uint64 // unix seconds; 0 if unknown
}

// QueueStatus holds per-round queue statistics.
type QueueStatus struct {
	Total      int `json:"total"`
	Pending    int `json:"pending"`
	Ready      int `json:"ready"`
	NotYetDue  int `json:"not_yet_due"`
	Processing int `json:"processing"`
	Submitted  int `json:"submitted"`
	Failed     int `json:"failed"`
}

// QueueSummary holds the public, round-level helper queue histogram.
// It intentionally omits proposal IDs, share indices, vote choices, nullifiers,
// tree positions, and exact submit times.
type QueueSummary struct {
	RoundID         string               `json:"round_id"`
	BucketSeconds   uint64               `json:"bucket_seconds"`
	CreatedAtTime   uint64               `json:"created_at_time"`
	VoteEndTime     uint64               `json:"vote_end_time"`
	GeneratedAt     uint64               `json:"generated_at"`
	LastMinuteStart uint64               `json:"last_minute_start"`
	Ready           int                  `json:"ready"`
	NotYetDue       int                  `json:"not_yet_due"`
	Processing      int                  `json:"processing"`
	Buckets         []QueueSummaryBucket `json:"buckets"`
}

// QueueSummaryBucket is one coarse time interval within a queue summary.
// Counts are bucketed by submit time and reported by current persisted state.
// Failed rows are reported immediately so operators can detect broken share
// processing without waiting for a later summary refresh.
type QueueSummaryBucket struct {
	Start          uint64 `json:"start"`
	End            uint64 `json:"end"`
	Submitted      int    `json:"submitted"`
	PendingFuture  int    `json:"pending_future"`
	OverduePending int    `json:"overdue_pending"`
	Processing     int    `json:"processing"`
	Failed         int    `json:"failed"`
	Total          int    `json:"total"`
}

// ExpiredRoundSummary holds queue counts for a round whose voting window has
// closed. Pending and Failed are both unsubmitted from the chain's perspective.
type ExpiredRoundSummary struct {
	RoundID   string
	Total     int
	Pending   int
	Submitted int
	Failed    int
}

func (s ExpiredRoundSummary) Unsubmitted() int {
	return s.Pending + s.Failed
}

// QueueExportVersion is the current JSON schema version for queue rescue artifacts.
const QueueExportVersion = 1

// QueueExport is the local rescue artifact for one round's helper queue.
// It is intentionally not exposed over HTTP. Treat files of this shape as
// sensitive because processable and failed rows can contain witness material.
type QueueExport struct {
	Version    int              `json:"version"`
	RoundID    string           `json:"round_id"`
	ExportedAt uint64           `json:"exported_at"`
	Round      QueueExportRound `json:"round"`
	Rows       []QueueExportRow `json:"rows"`
}

// QueueExportRound is the round metadata needed to preserve scheduling context.
type QueueExportRound struct {
	CreatedAtTime uint64 `json:"created_at_time"`
	VoteEndTime   uint64 `json:"vote_end_time"`
}

// QueueExportRow is one persisted share queue row. Terminal rows are exported
// for debugging, but import skips them so they cannot be processed again.
// Submitted rows should have witness material cleared. Failed rows can retain
// it until the helper confirms committed round closure and purges the queue.
// A corrupt row in any state can contain its exact raw share_comms bytes as
// base64; callers must treat that diagnostic field as witness material. Such a
// row is always exported as nonprocessable and skipped during import.
type QueueExportRow struct {
	ShareIndex          uint32             `json:"share_index"`
	SharesHash          string             `json:"shares_hash,omitempty"`
	ProposalID          uint32             `json:"proposal_id"`
	VoteDecision        uint32             `json:"vote_decision"`
	EncShare            EncryptedShareWire `json:"enc_share,omitempty"`
	P521Share           *P521ShareWire     `json:"p521_share,omitempty"`
	TreePosition        uint64             `json:"tree_position"`
	ShareComms          []string           `json:"share_comms,omitempty"`
	PrimaryBlind        string             `json:"primary_blind,omitempty"`
	State               ShareState         `json:"state"`
	Attempts            int                `json:"attempts"`
	VoteEndTime         uint64             `json:"vote_end_time"`
	SubmitAt            uint64             `json:"submit_at"`
	OriginalSubmitAt    uint64             `json:"original_submit_at,omitempty"`
	ReceivedAt          uint64             `json:"received_at"`
	Processable         bool               `json:"processable"`
	Corrupt             bool               `json:"corrupt,omitempty"`
	CorruptionReason    string             `json:"corruption_reason,omitempty"`
	RawShareCommsBase64 *string            `json:"raw_share_comms_base64,omitempty"`
}

// QueueImportOptions controls how processable rows from a rescue artifact are scheduled.
type QueueImportOptions struct {
	ForceReady bool
}

// QueueImportResult reports how an import handled each row in the rescue artifact.
type QueueImportResult struct {
	Inserted        int `json:"inserted"`
	Duplicates      int `json:"duplicates"`
	Conflicts       int `json:"conflicts"`
	SkippedTerminal int `json:"skipped_terminal"`
}

// ProofGenerator abstracts ZKP #3 proof generation for testing.
type ProofGenerator interface {
	// GenerateShareRevealProof generates a share reveal proof.
	// merklePath: 772-byte serialized Merkle path (from votetree.TreeHandle.Path)
	// shareComms: 16 × 32-byte per-share Poseidon commitments
	// primaryBlind: 32-byte blind factor for the revealed share
	// encC1, encC2: 32-byte compressed Pallas points of the revealed share
	// Returns proof bytes, nullifier (32 bytes), tree root (32 bytes).
	GenerateShareRevealProof(
		merklePath []byte,
		shareComms [votetypes.VoteCommitmentShareCount][32]byte,
		primaryBlind [32]byte,
		encC1 [32]byte,
		encC2 [32]byte,
		shareIndex uint32,
		proposalID, voteDecision uint32,
		roundID [32]byte,
	) (proof []byte, nullifier [32]byte, treeRoot [32]byte, err error)
}

// suite1PayloadValidator checks a suite 1 share's commitment relationships:
// Poseidon(blind, P.x, P.y, ct_digest(A, B)) must be share_comms[index] and
// the 16 commitments must hash to shares_hash. False with no error means
// the payload is inconsistent.
type suite1PayloadValidator func(
	sharesHash [32]byte,
	shareComms [votetypes.VoteCommitmentShareCount][32]byte,
	primaryBlind [32]byte,
	commitment [32]byte,
	ciphertext []byte,
	shareIndex uint32,
) (bool, error)

// suite1ProofGenerator generates ZKP3' proofs for suite 1 reveals.
type suite1ProofGenerator interface {
	GenerateShareRevealProofSuite1(
		merklePath []byte,
		shareComms [votetypes.VoteCommitmentShareCount][32]byte,
		primaryBlind [32]byte,
		commitment [32]byte,
		ciphertext [votetypes.P521CiphertextSize]byte,
		shareIndex uint32,
		proposalID, voteDecision uint32,
		roundID [32]byte,
	) (proof []byte, nullifier [32]byte, treeRoot [32]byte, err error)
}

// Suite1Deps are the helper's suite 1 (P-521 tally) hooks. A helper without
// them accepts only suite 0 shares.
type Suite1Deps struct {
	// RoundKey returns a round's crypto suite and ea_pk from committed chain
	// state.
	RoundKey         func(roundID string) (suite uint32, eaPk []byte, err error)
	PayloadValidator suite1PayloadValidator
	// ShareNullifier recomputes the share nullifier the bridge statement binds.
	ShareNullifier ShareNullifierHashFunc
	VerifyBridge   func(proof []byte, inputs zkp.Suite1RevealInputs) error
	Prover         suite1ProofGenerator
}

// TreeStatus holds lightweight commitment tree statistics.
type TreeStatus struct {
	LeafCount    uint64 `json:"leaf_count"`
	AnchorHeight uint64 `json:"anchor_height"`
}

// TreeReader abstracts commitment tree access from the keeper.
// Commitment trees are scoped per voting round; callers must use ForRound
// before round-specific tree lookups so concurrent shares cannot overwrite
// shared round state.
type TreeReader interface {
	// ForRound returns an isolated reader for the given voting round.
	ForRound(roundID []byte) TreeReader

	// LatestBlockHeight returns the latest locally committed chain height.
	LatestBlockHeight() uint64

	// GetTreeStatus returns lightweight tree statistics (leaf count + anchor height).
	GetTreeStatus() (TreeStatus, error)

	// MerklePath returns the 772-byte serialized Poseidon Merkle authentication
	// path for the leaf at position, anchored to the checkpoint at anchorHeight.
	// anchorHeight must correspond to a checkpoint that exists in the persistent
	// tree (i.e. a block height at which Checkpoint was called by EndBlocker).
	MerklePath(position uint64, anchorHeight uint32) ([]byte, error)

	// LeafAt returns the raw 32-byte vote commitment stored at the given tree
	// position, or nil if no leaf exists at that index.
	LeafAt(position uint64) ([]byte, error)
}
