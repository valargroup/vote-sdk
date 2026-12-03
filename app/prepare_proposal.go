package app

import (
	"encoding/hex"
	"fmt"
	"sync"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	cmttypes "github.com/cometbft/cometbft/types"

	"cosmossdk.io/core/store"
	"cosmossdk.io/log"

	sdk "github.com/cosmos/cosmos-sdk/types"
	stakingkeeper "github.com/cosmos/cosmos-sdk/x/staking/keeper"

	voteapi "github.com/valargroup/vote-sdk/api"
	"github.com/valargroup/vote-sdk/crypto/elgamal"
	"github.com/valargroup/vote-sdk/crypto/p521"
	"github.com/valargroup/vote-sdk/crypto/shamir"
	"github.com/valargroup/vote-sdk/sentry"
	votekeeper "github.com/valargroup/vote-sdk/x/vote/keeper"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// bsgsDefaultBound is the upper bound for the baby-step giant-step discrete
// log solver. 2^28 supports vote totals up to ~268 million.
const bsgsDefaultBound = types.TallyBSGSBound

// PrepareProposalInjector is a function that may inject txs into the block
// proposal. It receives the current tx list and returns the (possibly modified)
// tx list. Injectors should prepend their txs before the existing ones.
type PrepareProposalInjector = func(ctx sdk.Context, req *abci.RequestPrepareProposal, txs [][]byte) [][]byte

// resolveProposer maps the block proposer's consensus address to their
// validator operator address. Returns ("", err) on failure.
func resolveProposer(ctx sdk.Context, stakingKeeper *stakingkeeper.Keeper, proposerAddr []byte) (string, error) {
	consAddr := sdk.ConsAddress(proposerAddr)
	val, err := stakingKeeper.GetValidatorByConsAddr(ctx, consAddr)
	if err != nil {
		return "", err
	}
	return val.OperatorAddress, nil
}

// ComposedPrepareProposalHandler composes DKG contribution, ceremony ack,
// threshold partial decryption, and tally injection into a single
// sdk.PrepareProposalHandler. Injectors run sequentially:
//
//	dkg-contribute → ack → partialDecrypt → tally
func ComposedPrepareProposalHandler(
	dealInjector PrepareProposalInjector,
	ackInjector PrepareProposalInjector,
	partialDecryptInjector PrepareProposalInjector,
	tallyHandler sdk.PrepareProposalHandler,
	logger log.Logger,
) sdk.PrepareProposalHandler {
	return func(ctx sdk.Context, req *abci.RequestPrepareProposal) (*abci.ResponsePrepareProposal, error) {
		totalStart := time.Now()

		txs, submissionStats := filterVoteShareSubmissionTransactions(req.Txs)
		if submissionStats.duplicates > 0 || submissionStats.malformed > 0 || submissionStats.overLimit > 0 {
			logger.Info("PrepareProposal: filtered vote share submission transactions",
				"kept", submissionStats.kept,
				"duplicates", submissionStats.duplicates,
				"malformed", submissionStats.malformed,
				"over_limit", submissionStats.overLimit)
		}

		start := time.Now()
		txs = dealInjector(ctx, req, txs)
		logger.Info("PrepareProposal: dkg-contribute injector done", "duration_ms", time.Since(start).Milliseconds())

		start = time.Now()
		txs = ackInjector(ctx, req, txs)
		logger.Info("PrepareProposal: ack injector done", "duration_ms", time.Since(start).Milliseconds())

		start = time.Now()
		txs = partialDecryptInjector(ctx, req, txs)
		logger.Info("PrepareProposal: partial-decrypt injector done", "duration_ms", time.Since(start).Milliseconds())

		start = time.Now()
		modifiedReq := *req
		modifiedReq.Txs = txs
		resp, err := tallyHandler(ctx, &modifiedReq)
		logger.Info("PrepareProposal: tally injector done", "duration_ms", time.Since(start).Milliseconds())
		if err != nil || resp == nil {
			return resp, err
		}

		var dropped int
		resp.Txs, dropped = trimProposalToMaxTxBytes(resp.Txs, req.MaxTxBytes)
		if dropped > 0 {
			logger.Info("PrepareProposal: trimmed transactions to byte budget", "dropped", dropped, "max_tx_bytes", req.MaxTxBytes)
		}

		logger.Info("PrepareProposal: total duration", "duration_ms", time.Since(totalStart).Milliseconds())
		return resp, err
	}
}

// trimProposalToMaxTxBytes keeps the prioritized transaction prefix that fits
// Comet's protobuf-encoded transaction byte budget.
func trimProposalToMaxTxBytes(txs [][]byte, maxTxBytes int64) ([][]byte, int) {
	if maxTxBytes < 0 {
		return txs, 0
	}

	var totalBytes int64
	for i, txBytes := range txs {
		txSize := cmttypes.ComputeProtoSizeForTxs([]cmttypes.Tx{txBytes})
		if totalBytes+txSize > maxTxBytes {
			return txs[:i], len(txs) - i
		}
		totalBytes += txSize
	}
	return txs, 0
}

// TallyPrepareProposalHandler returns a PrepareProposalHandler that injects
// MsgSubmitTally for any round in TALLYING state.
//
// Reads stored partial decryptions from KV, waits until at least
// round.Threshold validators have submitted, then performs Lagrange
// interpolation in the exponent and BSGS.
func TallyPrepareProposalHandler(
	voteKeeper *votekeeper.Keeper,
	stakingKeeper *stakingkeeper.Keeper,
	ceremonyDir string,
	logger log.Logger,
) sdk.PrepareProposalHandler {
	var (
		bsgOnce sync.Once
		bsgs    *elgamal.BSGSTable
	)

	loadBSGS := func() *elgamal.BSGSTable {
		bsgOnce.Do(func() {
			logger.Info("PrepareProposal: building BSGS table", "bound", bsgsDefaultBound)
			bsgs = elgamal.NewBSGSTable(bsgsDefaultBound)
			logger.Info("PrepareProposal: BSGS table ready")
		})
		return bsgs
	}

	suite1Jobs := newSuite1TallyJobs()

	if ceremonyDir != "" {
		go loadBSGS()
		p521.WarmBSGS()
	}

	return func(ctx sdk.Context, req *abci.RequestPrepareProposal) (*abci.ResponsePrepareProposal, error) {
		txs := req.Txs

		if ceremonyDir == "" {
			return &abci.ResponsePrepareProposal{Txs: txs}, nil
		}

		proposerValAddr, err := resolveProposer(ctx, stakingKeeper, req.ProposerAddress)
		if err != nil {
			logger.Error("PrepareProposal: failed to resolve proposer validator", "err", err)
			return &abci.ResponsePrepareProposal{Txs: txs}, nil
		}

		kvStore := voteKeeper.OpenKVStore(ctx)

		// Find the first round in TALLYING state. We limit to one round per block
		// to bound PrepareProposal latency (BSGS decryption is expensive).
		var tallyRound *types.VoteRound
		if err := voteKeeper.IterateTallyingRounds(kvStore, func(round *types.VoteRound) bool {
			tallyRound = round
			return true // stop after first
		}); err != nil {
			logger.Error("PrepareProposal: failed to iterate tallying rounds", "err", err)
			sentry.CaptureErr(err, map[string]string{"handler": "PrepareProposal", "stage": "iterate_tallying_rounds"})
			return &abci.ResponsePrepareProposal{Txs: txs}, nil
		}

		if tallyRound == nil {
			return &abci.ResponsePrepareProposal{Txs: txs}, nil
		}

		var entries []*types.TallyEntry

		// Check whether any votes were cast (non-empty tally accumulators).
		hasAccumulators, err := roundHasAccumulators(kvStore, voteKeeper, tallyRound)
		if err != nil {
			logger.Error("PrepareProposal: failed to check tally accumulators", "err", err)
			sentry.CaptureErr(err, map[string]string{
				"handler":  "PrepareProposal",
				"stage":    "check_accumulators",
				"round_id": hex.EncodeToString(tallyRound.VoteRoundId),
			})
			return &abci.ResponsePrepareProposal{Txs: txs}, nil
		}

		if hasAccumulators {
			validatorCount, err := voteKeeper.CountPartialDecryptionValidators(kvStore, tallyRound.VoteRoundId)
			if err != nil {
				logger.Error("PrepareProposal: failed to count partial decryptions", "err", err)
				sentry.CaptureErr(err, map[string]string{
					"handler":  "PrepareProposal",
					"stage":    "count_partial_decryptions",
					"round_id": hex.EncodeToString(tallyRound.VoteRoundId),
				})
				return &abci.ResponsePrepareProposal{Txs: txs}, nil
			}
			if validatorCount < int(tallyRound.Threshold) {
				logger.Info("PrepareProposal: waiting for threshold partial decryptions",
					"round", hex.EncodeToString(tallyRound.VoteRoundId),
					"have", validatorCount, "need", tallyRound.Threshold)
				return &abci.ResponsePrepareProposal{Txs: txs}, nil
			}

			if tallyRound.CryptoSuite == types.CryptoSuiteP521 {
				var ready bool
				entries, ready, err = suite1Jobs.result(tallyRound.VoteRoundId, int(tallyRound.Threshold),
					func() ([]votekeeper.Suite1Accumulator, error) {
						return voteKeeper.LoadSuite1Accumulators(kvStore, tallyRound)
					}, logger)
				if err == nil && !ready {
					logger.Info("PrepareProposal: waiting for suite 1 tally job",
						"round", hex.EncodeToString(tallyRound.VoteRoundId))
					return &abci.ResponsePrepareProposal{Txs: txs}, nil
				}
			} else {
				entries, err = decryptRoundTalliesThreshold(kvStore, voteKeeper, tallyRound, loadBSGS())
			}
			if err != nil {
				logger.Error("PrepareProposal: threshold tally decryption failed",
					"round", hex.EncodeToString(tallyRound.VoteRoundId), "err", err)
				sentry.CaptureErr(err, map[string]string{
					"handler":  "PrepareProposal",
					"stage":    "threshold_tally_decryption",
					"round_id": hex.EncodeToString(tallyRound.VoteRoundId),
				})
				return &abci.ResponsePrepareProposal{Txs: txs}, nil
			}
		} else {
			logger.Info("PrepareProposal: no votes cast, finalizing with empty tally",
				"round", hex.EncodeToString(tallyRound.VoteRoundId))
		}

		msg := &types.MsgSubmitTally{
			VoteRoundId: tallyRound.VoteRoundId,
			Creator:     proposerValAddr,
			Entries:     entries,
		}

		txBytes, err := voteapi.EncodeVoteTx(msg)
		if err != nil {
			logger.Error("PrepareProposal: failed to encode tally tx",
				"round", hex.EncodeToString(tallyRound.VoteRoundId), "err", err)
			sentry.CaptureErr(err, map[string]string{
				"handler":  "PrepareProposal",
				"stage":    "encode_tally_tx",
				"round_id": hex.EncodeToString(tallyRound.VoteRoundId),
			})
			return &abci.ResponsePrepareProposal{Txs: txs}, nil
		}

		logger.Info("PrepareProposal: injecting MsgSubmitTally",
			"round", hex.EncodeToString(tallyRound.VoteRoundId),
			"entries", len(entries))
		txs = append([][]byte{txBytes}, txs...)

		return &abci.ResponsePrepareProposal{Txs: txs}, nil
	}
}

// decryptRoundTalliesThreshold decrypts all accumulated ciphertexts for a
// threshold-mode round using Lagrange interpolation in the exponent.
//
// For each non-empty (proposal, decision) accumulator it:
//  1. Retrieves all stored D_i = share_i * C1 partial decryptions from KV.
//  2. Calls shamir.CombinePartials to compute sum(λ_i * D_i) = ea_sk * C1.
//  3. Computes v*G = C2 - (ea_sk * C1).
//  4. Solves v with BSGS.
//
// No DecryptionProof is included in Step 1 (the DLEQ field stays nil).
// The on-chain SubmitTally handler verifies by re-deriving the same Lagrange
// combination from the stored partials.
func decryptRoundTalliesThreshold(
	kvStore store.KVStore,
	voteKeeper *votekeeper.Keeper,
	round *types.VoteRound,
	bsgs *elgamal.BSGSTable,
) ([]*types.TallyEntry, error) {
	// Load all partial decryptions for the round, grouped by accumulator key.
	pdMap, err := voteKeeper.GetPartialDecryptionsForRound(kvStore, round.VoteRoundId)
	if err != nil {
		return nil, fmt.Errorf("failed to get partial decryptions: %w", err)
	}

	var entries []*types.TallyEntry

	for _, proposal := range round.Proposals {
		tallyMap, err := voteKeeper.GetProposalTally(kvStore, round.VoteRoundId, proposal.Id)
		if err != nil {
			return nil, err
		}

		for decision, ctBytes := range tallyMap {
			ct, err := elgamal.UnmarshalCiphertext(ctBytes)
			if err != nil {
				return nil, err
			}

			accKey := votekeeper.AccumulatorKey(proposal.Id, decision)
			storedPartials := pdMap[accKey]

			if len(storedPartials) == 0 {
				return nil, fmt.Errorf("no partial decryptions stored for accumulator (proposal=%d, decision=%d)",
					proposal.Id, decision)
			}

			// Convert stored entries to shamir.PartialDecryption values.
			shamirPartials := make([]shamir.PartialDecryption, len(storedPartials))
			for i, pd := range storedPartials {
				point, err := elgamal.UnmarshalPoint(pd.PartialDecrypt)
				if err != nil {
					return nil, fmt.Errorf("invalid partial_decrypt for validator %d: %w", pd.ValidatorIndex, err)
				}
				shamirPartials[i] = shamir.PartialDecryption{
					Index: int(pd.ValidatorIndex),
					Di:    point,
				}
			}

			// Lagrange interpolation in the exponent: sum(λ_i * D_i) = ea_sk * C1.
			skC1, err := shamir.CombinePartials(shamirPartials, int(round.Threshold))
			if err != nil {
				return nil, fmt.Errorf("Lagrange combination failed for (proposal=%d, decision=%d): %w",
					proposal.Id, decision, err)
			}

			// v*G = C2 - ea_sk*C1
			vG := ct.C2.Sub(skC1)

			totalValue, err := bsgs.Solve(vG)
			if err != nil {
				return nil, fmt.Errorf("BSGS solve failed for (proposal=%d, decision=%d): %w",
					proposal.Id, decision, err)
			}

			entries = append(entries, &types.TallyEntry{
				ProposalId:   proposal.Id,
				VoteDecision: decision,
				TotalValue:   totalValue,
				// DecryptionProof is nil in Step 1; added in Step 2 with DLEQ.
			})
		}
	}

	return entries, nil
}

// roundHasAccumulators reports whether any (proposal, decision) tally
// accumulator is non-empty for the given round, i.e. at least one vote was
// cast. Used to distinguish the zero-vote case, which can be finalized
// immediately without waiting for partial decryptions.
func roundHasAccumulators(
	kvStore store.KVStore,
	voteKeeper *votekeeper.Keeper,
	round *types.VoteRound,
) (bool, error) {
	for _, proposal := range round.Proposals {
		tallyMap, err := voteKeeper.GetProposalTally(kvStore, round.VoteRoundId, proposal.Id)
		if err != nil {
			return false, err
		}
		if len(tallyMap) > 0 {
			return true, nil
		}
	}
	return false, nil
}
