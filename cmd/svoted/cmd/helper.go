package cmd

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"os"

	"cosmossdk.io/log"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/cosmos/cosmos-sdk/client"
	"github.com/cosmos/cosmos-sdk/server"
	"github.com/cosmos/cosmos-sdk/version"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"golang.org/x/sync/errgroup"

	"github.com/valargroup/vote-sdk/app"
	"github.com/valargroup/vote-sdk/ffi/sharetracking"
	"github.com/valargroup/vote-sdk/ffi/votecommitment"
	"github.com/valargroup/vote-sdk/ffi/votetree"
	"github.com/valargroup/vote-sdk/ffi/zkp/halo2"
	"github.com/valargroup/vote-sdk/internal/helper"
	votetypes "github.com/valargroup/vote-sdk/x/vote/types"
)

const (
	helperMaxConcurrentProofsV3Key       = "helper.max_concurrent_proofs_v3"
	legacyHelperMaxConcurrentProofsV2Key = "helper.max_concurrent_proofs_v2"
	legacyHelperMaxConcurrentProofsKey   = "helper.max_concurrent_proofs"
)

// addHelperFlags registers helper server CLI flags on the start command.
func addHelperFlags(cmd *cobra.Command) {
	cmd.Flags().Bool("no-helper", false, "Disable the helper server")
	cmd.Flags().String("helper-db-path", "", "Path to the helper SQLite database (default: $HOME/.svoted/helper.db)")
}

// helperPostSetup starts the helper server background processor.
// It captures the SvoteApp reference via the closure in initRootCmd.
func helperPostSetup(
	svoteApp **app.SvoteApp,
) func(svrCtx *server.Context, clientCtx client.Context, ctx context.Context, g *errgroup.Group) error {
	return func(svrCtx *server.Context, clientCtx client.Context, ctx context.Context, g *errgroup.Group) error {
		if *svoteApp == nil {
			return fmt.Errorf("helper: app not initialized")
		}

		logger := svrCtx.Logger.With("module", "helper")

		// Read config.
		cfg := readHelperConfig(svrCtx.Viper, logger)

		// Check CLI flag override.
		if v, _ := svrCtx.Viper.Get("no-helper").(bool); v {
			cfg.Disable = true
		}
		if cfg.Disable {
			logger.Info("helper server disabled")
			return nil
		}
		if !helperHalo2Available() {
			logger.Info("helper server disabled: binary built without halo2 support")
			return nil
		}

		// CLI flag override for DB path.
		if dbPath := svrCtx.Viper.GetString("helper-db-path"); dbPath != "" {
			cfg.DBPath = dbPath
		}

		// Env var fallback for Sentry DSN (app.toml takes precedence).
		if cfg.SentryDSN == "" {
			cfg.SentryDSN = os.Getenv("SENTRY_DSN")
		}
		if err := helper.InitSentry(cfg.SentryDSN, version.Version, svrCtx.Config.Moniker, logger); err != nil {
			logger.Error("sentry initialization failed", "error", err)
		}

		// Create the tree accessor that reads directly from the keeper's KV store.
		treeReader := &keeperTreeReader{
			app:    *svoteApp,
			logger: logger,
		}

		// Use the default (stub) proof generator — the real FFI prover is
		// connected via build tag. See prove.go / prove_default.go.
		prover := &halo2Prover{}

		homeDir := svrCtx.Config.RootDir
		shareNullifierChecker := func(roundIDHex string, shareNullifier []byte) (bool, error) {
			roundBytes, err := hex.DecodeString(roundIDHex)
			if err != nil {
				return false, fmt.Errorf("decode round id: %w", err)
			}
			ctx := (*svoteApp).NewUncachedContext(false, cmtproto.Header{})
			kvStore := (*svoteApp).VoteKeeper.OpenKVStore(ctx)
			return (*svoteApp).VoteKeeper.HasNullifier(kvStore, votetypes.NullifierTypeShare, roundBytes, shareNullifier)
		}
		h, err := helper.New(cfg, treeReader, prover, treeReader.GetRoundInfo, treeReader.GetRoundIsActive, treeReader.GetRoundIsClosed, (*svoteApp).HelperNodeReady, votecommitment.VoteCommitmentHash, votecommitment.ValidateSharePayload, treeReader.ValidateShareChoice, sharetracking.ShareNullifierHash, shareNullifierChecker, homeDir, logger)
		if err != nil {
			helper.CaptureErr(err, map[string]string{"stage": "helper_new"})
			return fmt.Errorf("helper: %w", err)
		}
		if h == nil {
			return nil // disabled
		}
		h.EnableSuite1(helper.Suite1Deps{
			RoundKey:         treeReader.GetRoundKey,
			PayloadValidator: votecommitment.ValidateSharePayloadSuite1,
			ShareNullifier:   sharetracking.ShareNullifierHash,
			VerifyBridge:     halo2.NewVerifier().VerifyBridge,
			Prover:           prover,
		})

		// Set helper on the app so RegisterAPIRoutes can register HTTP routes.
		(*svoteApp).SetHelper(h)

		// Start the background processor in the errgroup.
		// Close the store after the processor exits to avoid
		// "database is closed" errors from concurrent queries.
		g.Go(func() error {
			defer helper.FlushSentry()
			err := h.Start(ctx)
			h.Close()
			return err
		})

		logger.Info("helper server started")
		return nil
	}
}

// readHelperConfig reads the [helper] section from app.toml via viper. The v3
// proof-concurrency key intentionally does not inherit either legacy value so a
// binary upgrade safely resets existing validator-hosted helpers to two workers.
func readHelperConfig(v *viper.Viper, logger log.Logger) helper.Config {
	cfg := helper.DefaultConfig()

	if v.IsSet("helper.disable") {
		cfg.Disable = v.GetBool("helper.disable")
	}
	if v.IsSet("helper.api_token") {
		cfg.APIToken = v.GetString("helper.api_token")
	}
	if v.IsSet("helper.expose_queue_status") {
		cfg.ExposeQueueStatus = v.GetBool("helper.expose_queue_status")
	}
	if v.IsSet("helper.expose_queue_summary") {
		cfg.ExposeQueueSummary = v.GetBool("helper.expose_queue_summary")
	}
	if v.IsSet("helper.db_path") {
		cfg.DBPath = v.GetString("helper.db_path")
	}
	if v.IsSet("helper.chain_api_port") {
		cfg.ChainAPIPort = v.GetInt("helper.chain_api_port")
	}
	proofConcurrencySource := "v3 default"
	if v.IsSet(helperMaxConcurrentProofsV3Key) {
		cfg.MaxConcurrentProofs = v.GetInt(helperMaxConcurrentProofsV3Key)
		proofConcurrencySource = helperMaxConcurrentProofsV3Key
	}
	if cfg.MaxConcurrentProofs < 1 {
		logger.Warn(
			"invalid helper proof concurrency, using fallback",
			"key", helperMaxConcurrentProofsV3Key,
			"configured", cfg.MaxConcurrentProofs,
			"fallback", 2,
		)
		cfg.MaxConcurrentProofs = 2
	}
	for _, key := range []string{
		legacyHelperMaxConcurrentProofsKey,
		legacyHelperMaxConcurrentProofsV2Key,
	} {
		if v.IsSet(key) {
			logger.Warn(
				"deprecated helper proof concurrency setting ignored",
				"key", key,
				"configured", v.GetInt(key),
				"replacement", helperMaxConcurrentProofsV3Key,
			)
		}
	}
	logger.Info(
		"helper proof concurrency configured",
		"effective", cfg.MaxConcurrentProofs,
		"source", proofConcurrencySource,
	)
	if v.IsSet("helper.sentry_dsn") {
		cfg.SentryDSN = v.GetString("helper.sentry_dsn")
	}

	return cfg
}

// keeperTreeReader implements helper.TreeReader by reading directly from the
// vote keeper's KV store. Round-scoped readers are immutable so concurrent
// shares cannot overwrite each other's round context.
type keeperTreeReader struct {
	app     *app.SvoteApp
	logger  log.Logger
	roundID []byte
}

// ForRound returns an isolated reader scoped to the given voting round.
func (r *keeperTreeReader) ForRound(id []byte) helper.TreeReader {
	roundID := append([]byte(nil), id...)
	return &keeperTreeReader{
		app:     r.app,
		logger:  r.logger,
		roundID: roundID,
	}
}

// LatestBlockHeight returns the latest locally committed chain height.
func (r *keeperTreeReader) LatestBlockHeight() uint64 {
	return r.app.CheckTxBlockHeight()
}

// GetTreeStatus returns lightweight tree statistics without reading leaf data.
func (r *keeperTreeReader) GetTreeStatus() (helper.TreeStatus, error) {
	ctx := r.app.NewUncachedContext(false, cmtproto.Header{})
	kvStore := r.app.VoteKeeper.OpenKVStore(ctx)

	treeState, err := r.app.VoteKeeper.GetCommitmentTreeState(kvStore, r.roundID)
	if err != nil {
		return helper.TreeStatus{}, fmt.Errorf("get tree state: %w", err)
	}

	var anchorHeight uint64
	latestHeight := uint64(r.app.LastBlockHeight())
	for h := latestHeight; h > 0; h-- {
		root, err := r.app.VoteKeeper.GetCommitmentRootAtHeight(kvStore, r.roundID, h)
		if err != nil {
			continue
		}
		if root != nil {
			anchorHeight = h
			break
		}
	}

	return helper.TreeStatus{
		LeafCount:    treeState.NextIndex,
		AnchorHeight: anchorHeight,
	}, nil
}

// MerklePath returns the 772-byte Poseidon Merkle authentication path for the
// leaf at position, anchored to the checkpoint at anchorHeight.
//
// Instead of loading all leaves and rebuilding an ephemeral tree (O(n)), this
// opens a fresh KV-backed TreeHandle that reads only the frontier shard, cap,
// and checkpoints (O(1)), then calls Path() which traverses O(depth) shards.
// The handle is created from a snapshot KV store separate from the EndBlocker's
// kvProxy, so there is no concurrency conflict.
func (r *keeperTreeReader) MerklePath(position uint64, anchorHeight uint32) ([]byte, error) {
	ctx := r.app.NewUncachedContext(false, cmtproto.Header{})
	kvStore := r.app.VoteKeeper.OpenKVStore(ctx)

	treeState, err := r.app.VoteKeeper.GetCommitmentTreeState(kvStore, r.roundID)
	if err != nil {
		return nil, fmt.Errorf("get tree state: %w", err)
	}

	// Create a KV-backed handle from the snapshot store with a round-scoped
	// prefix. ShardTree reads only the frontier shard + cap + checkpoints on
	// creation — no leaf replay.
	proxy := &votetree.KvStoreProxy{
		Current: kvStore,
		Prefix:  votetypes.RoundTreeKey(r.roundID),
	}
	h, err := votetree.NewTreeHandleWithKV(proxy, treeState.NextIndex)
	if err != nil {
		return nil, fmt.Errorf("create kv tree handle: %w", err)
	}
	defer h.Close()

	return h.Path(position, anchorHeight)
}

// LeafAt returns the raw 32-byte vote commitment stored at the given tree
// position, or nil if no leaf exists at that index.
func (r *keeperTreeReader) LeafAt(position uint64) ([]byte, error) {
	ctx := r.app.NewUncachedContext(false, cmtproto.Header{})
	kvStore := r.app.VoteKeeper.OpenKVStore(ctx)
	return kvStore.Get(votetypes.CommitmentLeafKey(r.roundID, position))
}

// GetRoundInfo reads a vote round directly from the keeper's KV store and
// returns the helper metadata. Returns ErrUnknownRound when the round doesn't
// exist; other errors (KV failures) are returned unwrapped so the caller can
// distinguish client errors from infrastructure failures.
func (r *keeperTreeReader) GetRoundInfo(roundID string) (helper.RoundInfo, error) {
	roundBytes, err := hex.DecodeString(roundID)
	if err != nil {
		return helper.RoundInfo{}, fmt.Errorf("%w: invalid round_id hex: %v", helper.ErrUnknownRound, err)
	}
	ctx := r.app.NewUncachedContext(false, cmtproto.Header{})
	kvStore := r.app.VoteKeeper.OpenKVStore(ctx)
	round, err := r.app.VoteKeeper.GetVoteRound(kvStore, roundBytes)
	if err != nil {
		if errors.Is(err, votetypes.ErrRoundNotFound) {
			return helper.RoundInfo{}, fmt.Errorf("%w: %s", helper.ErrUnknownRound, roundID)
		}
		return helper.RoundInfo{}, fmt.Errorf("read round %s: %w", roundID, err)
	}
	return helper.RoundInfo{
		CreatedAtTime: round.CreatedAtTime,
		VoteEndTime:   round.VoteEndTime,
	}, nil
}

// GetRoundKey returns a round's crypto suite and ea_pk from committed state.
func (r *keeperTreeReader) GetRoundKey(roundID string) (uint32, []byte, error) {
	roundBytes, err := hex.DecodeString(roundID)
	if err != nil {
		return 0, nil, fmt.Errorf("%w: invalid round_id hex: %v", helper.ErrUnknownRound, err)
	}
	ctx := r.app.NewUncachedContext(false, cmtproto.Header{})
	round, err := r.app.VoteKeeper.GetVoteRound(r.app.VoteKeeper.OpenKVStore(ctx), roundBytes)
	if err != nil {
		if errors.Is(err, votetypes.ErrRoundNotFound) {
			return 0, nil, fmt.Errorf("%w: %s", helper.ErrUnknownRound, roundID)
		}
		return 0, nil, fmt.Errorf("read round %s: %w", roundID, err)
	}
	return round.CryptoSuite, round.EaPk, nil
}

// ValidateShareChoice checks proposal and option membership against the
// immutable round configuration stored by the vote keeper.
func (r *keeperTreeReader) ValidateShareChoice(roundID string, proposalID, voteDecision uint32) error {
	roundBytes, err := hex.DecodeString(roundID)
	if err != nil {
		return fmt.Errorf("%w: invalid round_id hex: %v", helper.ErrUnknownRound, err)
	}
	ctx := r.app.NewUncachedContext(false, cmtproto.Header{})
	kvStore := r.app.VoteKeeper.OpenKVStore(ctx)
	round, err := r.app.VoteKeeper.GetVoteRound(kvStore, roundBytes)
	if err != nil {
		if errors.Is(err, votetypes.ErrRoundNotFound) {
			return fmt.Errorf("%w: %s", helper.ErrUnknownRound, roundID)
		}
		return fmt.Errorf("read round for share choice: %w", err)
	}
	if len(round.Proposals) < int(votetypes.MinProposalID) || len(round.Proposals) > votetypes.MaxProposals {
		return fmt.Errorf("round has invalid proposal count %d", len(round.Proposals))
	}
	if proposalID < votetypes.MinProposalID || int(proposalID) > len(round.Proposals) {
		return fmt.Errorf("%w: proposal_id %d out of range [1, %d]", helper.ErrInvalidRoundChoice, proposalID, len(round.Proposals))
	}
	proposal := round.Proposals[proposalID-1]
	if proposal == nil {
		return fmt.Errorf("round contains nil proposal at id %d", proposalID)
	}
	if len(proposal.Options) < votetypes.MinVoteOptions || len(proposal.Options) > votetypes.MaxVoteOptions {
		return fmt.Errorf("round proposal %d has invalid option count %d", proposalID, len(proposal.Options))
	}
	if err := votetypes.ValidateVoteChoice(proposalID, voteDecision, proposal.Options); err != nil {
		return fmt.Errorf("%w: %v", helper.ErrInvalidRoundChoice, err)
	}
	return nil
}

// GetRoundIsActive returns true if CheckTx is ready and the round has ACTIVE status.
func (r *keeperTreeReader) GetRoundIsActive(roundID string) (bool, error) {
	status, err := r.getRoundStatus(roundID)
	return status == votetypes.SessionStatus_SESSION_STATUS_ACTIVE, err
}

// GetRoundIsClosed requires a committed terminal or tallying status. An inactive
// pending round, missing round, or unavailable post-restart state is not closure.
func (r *keeperTreeReader) GetRoundIsClosed(roundID string) (bool, error) {
	status, err := r.getRoundStatus(roundID)
	if err != nil {
		return false, err
	}
	switch status {
	case votetypes.SessionStatus_SESSION_STATUS_TALLYING,
		votetypes.SessionStatus_SESSION_STATUS_FINALIZED,
		votetypes.SessionStatus_SESSION_STATUS_CEREMONY_FAILED:
		return true, nil
	default:
		return false, nil
	}
}

// getRoundStatus reads committed state only after the post-restart readiness gate.
func (r *keeperTreeReader) getRoundStatus(roundID string) (votetypes.SessionStatus, error) {
	if !r.app.CheckTxBlockTimeReady() {
		return votetypes.SessionStatus_SESSION_STATUS_UNSPECIFIED, helper.ErrCheckTxNotReady
	}

	roundBytes, err := hex.DecodeString(roundID)
	if err != nil {
		return votetypes.SessionStatus_SESSION_STATUS_UNSPECIFIED, fmt.Errorf("invalid round_id hex: %v", err)
	}
	ctx := r.app.NewUncachedContext(false, cmtproto.Header{})
	kvStore := r.app.VoteKeeper.OpenKVStore(ctx)
	round, err := r.app.VoteKeeper.GetVoteRound(kvStore, roundBytes)
	if err != nil {
		if errors.Is(err, votetypes.ErrRoundNotFound) {
			return votetypes.SessionStatus_SESSION_STATUS_UNSPECIFIED, fmt.Errorf("%w: %s", helper.ErrUnknownRound, roundID)
		}
		return votetypes.SessionStatus_SESSION_STATUS_UNSPECIFIED, err
	}
	return round.Status, nil
}

// halo2Prover wraps the CGo proof generation function.
type halo2Prover struct{}

func (p *halo2Prover) GenerateShareRevealProof(
	merklePath []byte,
	shareComms [16][32]byte,
	primaryBlind [32]byte,
	encC1 [32]byte,
	encC2 [32]byte,
	shareIndex uint32,
	proposalID, voteDecision uint32,
	roundID [32]byte,
) (proof []byte, nullifier [32]byte, treeRoot [32]byte, err error) {
	return halo2GenerateShareRevealProof(
		merklePath, shareComms, primaryBlind, encC1, encC2,
		shareIndex, proposalID, voteDecision, roundID,
	)
}

// GenerateShareRevealProofSuite1 generates a ZKP3' proof through the FFI.
func (p *halo2Prover) GenerateShareRevealProofSuite1(
	merklePath []byte,
	shareComms [16][32]byte,
	primaryBlind [32]byte,
	commitment [32]byte,
	ciphertext [votetypes.P521CiphertextSize]byte,
	shareIndex uint32,
	proposalID, voteDecision uint32,
	roundID [32]byte,
) (proof []byte, nullifier [32]byte, treeRoot [32]byte, err error) {
	return halo2.GenerateShareRevealProofSuite1(
		merklePath, shareComms, primaryBlind, commitment, ciphertext,
		shareIndex, proposalID, voteDecision, roundID,
	)
}
