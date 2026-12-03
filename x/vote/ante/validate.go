// Package ante implements the validation pipeline for vote module transactions.
//
// This pipeline runs inside the custom ABCI handlers (CheckTx/FinalizeBlock),
// NOT the standard Cosmos SDK AnteDecorator chain. Since vote transactions
// bypass the Cosmos SDK Tx envelope entirely (see Phase 5), validation is a
// direct function call rather than composable decorators.
//
// Validation order:
//  1. Basic field validation (stateless)
//  2. Vote round existence and liveness check (stateful, KV read)
//  3. Cast proposal existence check (stateful, KV read) — runs even on RecheckTx
//  4. Nullifier uniqueness check (stateful, KV read) — runs even on RecheckTx
//  5. RedPallas signature verification — skipped on RecheckTx
//  6. ZKP verification — skipped on RecheckTx
package ante

import (
	"context"
	"encoding/hex"
	"fmt"

	"github.com/valargroup/vote-sdk/crypto/elgamal"
	"github.com/valargroup/vote-sdk/ffi/redpallas"
	"github.com/valargroup/vote-sdk/ffi/tx1"
	"github.com/valargroup/vote-sdk/ffi/votetree"
	"github.com/valargroup/vote-sdk/ffi/zkp"
	"github.com/valargroup/vote-sdk/x/vote/keeper"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// ValidateOpts configures the validation pipeline.
type ValidateOpts struct {
	// IsRecheck is true when running RecheckTx (mempool re-validation after
	// a new block commit). When true, expensive signature and ZKP checks are
	// skipped. Round, proposal, and nullifier checks still run.
	IsRecheck bool

	// SigVerifier is the RedPallas signature verifier.
	// Production: redpallas.NewVerifier() (requires -tags redpallas build).
	// Tests: redpallas.NewMockVerifier() (always succeeds, no FFI needed).
	SigVerifier redpallas.Verifier

	// ZKPVerifier is the zero-knowledge proof verifier.
	// Production: halo2.NewVerifier() (requires -tags halo2 build).
	// Tests: zkp.NewMockVerifier() (always succeeds, no FFI needed).
	ZKPVerifier zkp.Verifier
}

// ValidateVoteTx runs the full validation pipeline for a vote module transaction.
//
// The pipeline is designed to be called from:
//   - CheckTx: full validation (basic + round + proposals + nullifiers + sig + ZKP)
//   - RecheckTx: lightweight re-validation (basic + round + proposals + nullifiers)
//   - FinalizeBlock: full validation before keeper execution
func ValidateVoteTx(ctx context.Context, msg types.VoteMessage, k *keeper.Keeper, opts ValidateOpts) (retErr error) {
	observation := defaultVerificationMetrics.begin(ctx, msg, opts.IsRecheck)
	defer func() {
		if panicValue := recover(); panicValue != nil {
			observation.finishPanic()
			panic(panicValue)
		}
		observation.finish(retErr)
	}()

	// 1. Basic field validation (stateless).
	if err := observation.observe("basic_validation", msg.ValidateBasic); err != nil {
		return fmt.Errorf("basic validation failed: %w", err)
	}

	// 2. Vote round existence and status check (message-type-aware).
	// MsgCreateVotingSession returns nil for GetVoteRoundId() since the round
	// doesn't exist yet — skip the check in that case.
	if err := observation.observe("round_validation", func() error {
		roundID := msg.GetVoteRoundId()
		if roundID == nil {
			return nil
		}
		switch m := msg.(type) {
		case *types.MsgSubmitTally:
			// MsgSubmitTally requires strictly TALLYING status.
			if err := k.ValidateRoundForTally(ctx, roundID); err != nil {
				return err
			}
			// Creator must be the block proposer; rejected entirely in CheckTx.
			return k.ValidateProposerIsCreator(ctx, m.Creator, "MsgSubmitTally")
		default:
			return k.ValidateRoundForVoting(ctx, roundID)
		}
	}); err != nil {
		return err
	}

	// 3. Reject nonexistent cast proposals before paying for any signatures or
	// proofs. Late rejection in the message server leaves authorization unspent
	// and lets fresh signatures repeatedly admit the same proofs to the mempool.
	var votes []*types.MsgCastVote
	switch m := msg.(type) {
	case *types.MsgCastVote:
		votes = []*types.MsgCastVote{m}
	case *types.MsgCastVoteBatch:
		votes = m.Votes
	case *types.MsgDelegateAndCastVoteBatch:
		votes = m.Batch.Votes
	}
	if err := observation.observe("proposal_validation", func() error {
		if len(votes) > 0 {
			kvStore := k.OpenKVStore(ctx)
			for _, vote := range votes {
				if err := k.ValidateProposalId(kvStore, vote.VoteRoundId, vote.ProposalId); err != nil {
					return err
				}
			}
		}
		return nil
	}); err != nil {
		return err
	}

	// 4. Nullifier uniqueness (ALWAYS runs, even on RecheckTx).
	// Nullifiers may have been consumed by the block that was just committed,
	// so we must re-check every time. Nullifiers are scoped by type + round.
	if err := observation.observe("nullifier_validation", func() error {
		if composite, ok := msg.(*types.MsgDelegateAndCastVoteBatch); ok {
			if err := k.CheckNullifiersUnique(ctx, types.NullifierTypeGov, composite.GetVoteRoundId(), composite.Delegation.GovNullifiers); err != nil {
				return err
			}
			return k.CheckNullifiersUnique(ctx, types.NullifierTypeVoteAuthorityNote, composite.GetVoteRoundId(), composite.Batch.GetNullifiers())
		}
		if nullifiers := msg.GetNullifiers(); len(nullifiers) > 0 {
			return k.CheckNullifiersUnique(ctx, msg.GetNullifierType(), msg.GetVoteRoundId(), nullifiers)
		}
		return nil
	}); err != nil {
		return err
	}

	// Skip expensive cryptographic checks on RecheckTx.
	if opts.IsRecheck {
		return nil
	}

	// 5–6. Per-message-type signature and ZKP verification.
	return verifyProofs(ctx, msg, k, opts, observation)
}

// verifyProofs dispatches to the appropriate signature and ZKP verifier
// based on the concrete message type.
func verifyProofs(ctx context.Context, msg types.VoteMessage, k *keeper.Keeper, opts ValidateOpts, observation *verificationObservation) error {
	switch m := msg.(type) {
	case *types.MsgCreateVotingSession:
		// No cryptographic verification needed for session setup.
		return nil

	case *types.MsgDelegateVote:
		return verifyDelegation(ctx, m, k, opts, observation)

	case *types.MsgCastVote:
		return verifyCastVote(ctx, m, k, opts, observation)

	case *types.MsgCastVoteBatch:
		return verifyCastVoteBatch(ctx, m, k, opts, observation)

	case *types.MsgDelegateAndCastVoteBatch:
		return verifyDelegateAndCastVoteBatch(ctx, m, k, opts, observation)

	case *types.MsgRevealShare:
		return verifyRevealShare(ctx, m, k, opts, observation)

	case *types.MsgSubmitTally:
		// No cryptographic verification needed for tally submission.
		// Authorization is checked via creator match in step 2.
		return nil

	default:
		return observation.observe("message_dispatch", func() error {
			return fmt.Errorf("unknown vote message type: %T", msg)
		})
	}
}

// verifyDelegateAndCastVoteBatch verifies the delegation and then anchors the
// first cast proof to the one-leaf tree containing the delegation's VAN. Later
// cast proofs are chained through their predecessor's successor VAN exactly as
// in an ordinary atomic cast batch.
func verifyDelegateAndCastVoteBatch(ctx context.Context, msg *types.MsgDelegateAndCastVoteBatch, k *keeper.Keeper, opts ValidateOpts, observation *verificationObservation) error {
	var digest []byte
	_ = observation.observe("cast_sighash", func() error {
		digest = types.ComputeDelegateAndCastVoteBatchSighash(msg)
		return nil
	})
	for i, vote := range msg.Batch.Votes {
		if err := observation.observe("cast_key_decode", func() error {
			_, err := elgamal.UnmarshalPublicKey(vote.RVpk)
			return err
		}); err != nil {
			return fmt.Errorf("%w: batch votes[%d] r_vpk: %v", types.ErrInvalidSignature, i, err)
		}
		if err := observation.observe("cast_signature", func() error {
			return opts.SigVerifier.Verify(vote.RVpk, digest, vote.VoteAuthSig)
		}); err != nil {
			return fmt.Errorf("%w: batch votes[%d]: %v", types.ErrInvalidSignature, i, err)
		}
	}

	if err := verifyDelegation(ctx, msg.Delegation, k, opts, observation); err != nil {
		return fmt.Errorf("delegation: %w", err)
	}

	kvStore := k.OpenKVStore(ctx)
	var round *types.VoteRound
	if err := observation.observe("round_lookup", func() error {
		var err error
		round, err = k.GetVoteRound(kvStore, msg.GetVoteRoundId())
		return err
	}); err != nil {
		return fmt.Errorf("failed to look up round for ZKP inputs: %w", err)
	}
	if err := validateCastsSuite(round, msg.Batch.Votes); err != nil {
		return err
	}
	var proofRoot []byte
	if err := observation.observe("synthetic_root", func() error {
		var err error
		proofRoot, err = votetree.SingleLeafRoot(msg.Delegation.VanCmx)
		return err
	}); err != nil {
		return fmt.Errorf("derive delegation synthetic root: %w", err)
	}
	for i, vote := range msg.Batch.Votes {
		if err := observation.observe("cast_proof", func() error {
			return verifyVoteCommitmentProof(vote, proofRoot, round, opts.ZKPVerifier)
		}); err != nil {
			return fmt.Errorf("batch votes[%d]: %w", i, err)
		}
		if i+1 < len(msg.Batch.Votes) {
			if err := observation.observe("synthetic_root", func() error {
				var err error
				proofRoot, err = votetree.SingleLeafRoot(vote.VoteAuthorityNoteNew)
				return err
			}); err != nil {
				return fmt.Errorf("derive synthetic root after batch votes[%d]: %w", i, err)
			}
		}
	}
	return nil
}

// verifyDelegation verifies both the RedPallas signature and ZKP #1 for
// a MsgDelegateVote. It looks up the session to pass nc_root and
// nullifier_imt_root as ZKP public inputs.
func verifyDelegation(ctx context.Context, msg *types.MsgDelegateVote, k *keeper.Keeper, opts ValidateOpts, observation *verificationObservation) error {
	// Validate rk is a valid on-curve non-identity Pallas point before
	// passing to the FFI. This makes the Go layer self-sufficient against
	// the identity-point signature bypass regardless of Rust-side checks.
	if err := observation.observe("delegation_key_decode", func() error {
		_, err := elgamal.UnmarshalPublicKey(msg.Rk)
		return err
	}); err != nil {
		return fmt.Errorf("%w: rk: %v", types.ErrInvalidSignature, err)
	}

	var canonicalSighash []byte
	if err := observation.observe("delegation_sighash", func() error {
		var err error
		canonicalSighash, err = tx1.ComputeDelegationSighash(msg.Tx1Effects)
		return err
	}); err != nil {
		return fmt.Errorf("%w: tx1_effects: %v", types.ErrInvalidField, err)
	}

	// Verify the RedPallas signature over the digest reconstructed from the
	// supplied Ironwood transaction effects.
	if err := observation.observe("delegation_signature", func() error {
		return opts.SigVerifier.Verify(msg.Rk, canonicalSighash, msg.SpendAuthSig)
	}); err != nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidSignature, err)
	}

	// Look up the session to get nc_root and nullifier_imt_root for ZKP inputs.
	kvStore := k.OpenKVStore(ctx)
	var round *types.VoteRound
	if err := observation.observe("round_lookup", func() error {
		var err error
		round, err = k.GetVoteRound(kvStore, msg.VoteRoundId)
		return err
	}); err != nil {
		return fmt.Errorf("failed to look up round for ZKP inputs: %w", err)
	}

	// ZKP #1: delegation proof.
	govNullifiersHex := make([]string, len(msg.GovNullifiers))
	for i, n := range msg.GovNullifiers {
		govNullifiersHex[i] = hex.EncodeToString(n)
	}
	k.Logger().Info("VerifyDelegation inputs",
		"rk", hex.EncodeToString(msg.Rk),
		"signed_note_nullifier", hex.EncodeToString(msg.SignedNoteNullifier),
		"cmx_new", hex.EncodeToString(msg.CmxNew),
		"van_cmx", hex.EncodeToString(msg.VanCmx),
		"gov_nullifiers", govNullifiersHex,
		"vote_round_id", hex.EncodeToString(msg.VoteRoundId),
		types.SessionKeyNcRoot, hex.EncodeToString(round.NcRoot),
		types.SessionKeyNullifierImtRoot, hex.EncodeToString(round.NullifierImtRoot),
	)
	if err := observation.observe("delegation_proof", func() error {
		return opts.ZKPVerifier.VerifyDelegation(msg.Proof, zkp.DelegationInputs{
			Rk:                  msg.Rk,
			SignedNoteNullifier: msg.SignedNoteNullifier,
			CmxNew:              msg.CmxNew,
			VanCmx:              msg.VanCmx,
			GovNullifiers:       msg.GovNullifiers,
			VoteRoundId:         msg.VoteRoundId,
			NcRoot:              round.NcRoot,
			NullifierImtRoot:    round.NullifierImtRoot,
		})
	}); err != nil {
		return fmt.Errorf("%w: delegation: %v", types.ErrInvalidProof, err)
	}

	return nil
}

// verifyCastVote verifies the RedPallas signature and ZKP #2 for a MsgCastVote.
// It looks up the session to get ea_pk and the commitment tree root at the
// anchor height, mirroring how verifyDelegation fetches nc_root and nf_imt_root.
func verifyCastVote(ctx context.Context, msg *types.MsgCastVote, k *keeper.Keeper, opts ValidateOpts, observation *verificationObservation) error {
	// Compute the canonical sighash from message fields and verify the
	// RedPallas signature over it. r_vpk is the compressed randomized voting
	// key; the ZKP proves it equals vsk.ak + [alpha_v]*G (condition 4).
	// Validate r_vpk is a valid on-curve non-identity Pallas point before
	// passing to the FFI. This makes the Go layer self-sufficient against
	// the identity-point signature bypass regardless of Rust-side checks.
	if err := observation.observe("cast_key_decode", func() error {
		_, err := elgamal.UnmarshalPublicKey(msg.RVpk)
		return err
	}); err != nil {
		return fmt.Errorf("%w: r_vpk: %v", types.ErrInvalidSignature, err)
	}
	var sighash []byte
	_ = observation.observe("cast_sighash", func() error {
		sighash = types.ComputeCastVoteSighash(msg)
		return nil
	})
	if err := observation.observe("cast_signature", func() error {
		return opts.SigVerifier.Verify(msg.RVpk, sighash, msg.VoteAuthSig)
	}); err != nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidSignature, err)
	}

	kvStore := k.OpenKVStore(ctx)

	// Fetch vote commitment tree root at the anchor height for this round.
	var root []byte
	if err := observation.observe("commitment_root_lookup", func() error {
		var err error
		root, err = k.GetCommitmentRootAtHeight(kvStore, msg.VoteRoundId, msg.VoteCommTreeAnchorHeight)
		if err != nil {
			return fmt.Errorf("failed to get commitment tree root at height %d: %w", msg.VoteCommTreeAnchorHeight, err)
		}
		if root == nil {
			return fmt.Errorf("%w: no commitment tree root at height %d", types.ErrInvalidAnchorHeight, msg.VoteCommTreeAnchorHeight)
		}
		return nil
	}); err != nil {
		return err
	}

	// Fetch the session to get the election authority public key.
	var round *types.VoteRound
	if err := observation.observe("round_lookup", func() error {
		var err error
		round, err = k.GetVoteRound(kvStore, msg.VoteRoundId)
		return err
	}); err != nil {
		return fmt.Errorf("failed to look up round for ZKP inputs: %w", err)
	}
	if err := keeper.ValidateCastSuite(round, msg.EaPkDigest); err != nil {
		return err
	}

	return observation.observe("cast_proof", func() error {
		return verifyVoteCommitmentProof(msg, root, round, opts.ZKPVerifier)
	})
}

// verifyCastVoteBatch verifies all batch-wide signatures before paying for any
// proofs. The first proof uses the real chain root at the shared anchor. Each
// later proof uses the canonical single-leaf root of its predecessor's new VAN.
func verifyCastVoteBatch(ctx context.Context, msg *types.MsgCastVoteBatch, k *keeper.Keeper, opts ValidateOpts, observation *verificationObservation) error {
	var digest []byte
	_ = observation.observe("cast_sighash", func() error {
		digest = types.ComputeCastVoteBatchSighash(msg)
		return nil
	})
	for i, vote := range msg.Votes {
		if err := observation.observe("cast_key_decode", func() error {
			_, err := elgamal.UnmarshalPublicKey(vote.RVpk)
			return err
		}); err != nil {
			return fmt.Errorf("%w: votes[%d] r_vpk: %v", types.ErrInvalidSignature, i, err)
		}
		if err := observation.observe("cast_signature", func() error {
			return opts.SigVerifier.Verify(vote.RVpk, digest, vote.VoteAuthSig)
		}); err != nil {
			return fmt.Errorf("%w: votes[%d]: %v", types.ErrInvalidSignature, i, err)
		}
	}

	first := msg.Votes[0]
	kvStore := k.OpenKVStore(ctx)
	var root []byte
	if err := observation.observe("commitment_root_lookup", func() error {
		var err error
		root, err = k.GetCommitmentRootAtHeight(kvStore, first.VoteRoundId, first.VoteCommTreeAnchorHeight)
		if err != nil {
			return fmt.Errorf("failed to get commitment tree root at height %d: %w", first.VoteCommTreeAnchorHeight, err)
		}
		if root == nil {
			return fmt.Errorf("%w: no commitment tree root at height %d", types.ErrInvalidAnchorHeight, first.VoteCommTreeAnchorHeight)
		}
		return nil
	}); err != nil {
		return err
	}

	var round *types.VoteRound
	if err := observation.observe("round_lookup", func() error {
		var err error
		round, err = k.GetVoteRound(kvStore, first.VoteRoundId)
		return err
	}); err != nil {
		return fmt.Errorf("failed to look up round for ZKP inputs: %w", err)
	}
	if err := validateCastsSuite(round, msg.Votes); err != nil {
		return err
	}

	proofRoot := root
	for i, vote := range msg.Votes {
		if err := observation.observe("cast_proof", func() error {
			return verifyVoteCommitmentProof(vote, proofRoot, round, opts.ZKPVerifier)
		}); err != nil {
			return fmt.Errorf("votes[%d]: %w", i, err)
		}
		if i+1 < len(msg.Votes) {
			if err := observation.observe("synthetic_root", func() error {
				var err error
				proofRoot, err = votetree.SingleLeafRoot(vote.VoteAuthorityNoteNew)
				return err
			}); err != nil {
				return fmt.Errorf("derive synthetic root after votes[%d]: %w", i, err)
			}
		}
	}

	return nil
}

// validateCastsSuite checks every cast's ea_pk_digest against the round.
func validateCastsSuite(round *types.VoteRound, votes []*types.MsgCastVote) error {
	for i, vote := range votes {
		if err := keeper.ValidateCastSuite(round, vote.EaPkDigest); err != nil {
			return fmt.Errorf("votes[%d]: %w", i, err)
		}
	}
	return nil
}

// verifyVoteCommitmentProof verifies a cast's ZKP2 (suite 0, against the
// round's ea_pk) or ZKP2' (suite 1, which has no ea_pk input).
func verifyVoteCommitmentProof(msg *types.MsgCastVote, root []byte, round *types.VoteRound, verifier zkp.Verifier) error {
	inputs := zkp.VoteCommitmentInputs{
		VanNullifier:         msg.VanNullifier,
		RVpk:                 msg.RVpk,
		VoteAuthorityNoteNew: msg.VoteAuthorityNoteNew,
		VoteCommitment:       msg.VoteCommitment,
		ProposalId:           msg.ProposalId,
		VoteRoundId:          msg.VoteRoundId,
		AnchorHeight:         msg.VoteCommTreeAnchorHeight,
		VoteCommTreeRoot:     root,
		EaPk:                 round.EaPk,
	}
	verify := verifier.VerifyVoteCommitment
	if round.CryptoSuite == types.CryptoSuiteP521 {
		verify = verifier.VerifyVoteCommitmentSuite1
	}
	if err := verify(msg.Proof, inputs); err != nil {
		return fmt.Errorf("%w: vote commitment: %v", types.ErrInvalidProof, err)
	}

	return nil
}

// verifyRevealShare verifies ZKP #3 for a MsgRevealShare.
// It looks up the vote commitment tree root at the anchor height specified
// in the message and includes it as a public input to the ZKP verifier.
func verifyRevealShare(ctx context.Context, msg *types.MsgRevealShare, k *keeper.Keeper, opts ValidateOpts, observation *verificationObservation) error {
	// Look up the commitment tree root at the specified anchor height for this round.
	kvStore := k.OpenKVStore(ctx)
	var treeRoot []byte
	if err := observation.observe("commitment_root_lookup", func() error {
		var err error
		treeRoot, err = k.GetCommitmentRootAtHeight(kvStore, msg.VoteRoundId, msg.VoteCommTreeAnchorHeight)
		if err != nil {
			return fmt.Errorf("failed to look up commitment tree root: %w", err)
		}
		if treeRoot == nil {
			return &types.CommitmentRootUnavailableError{AnchorHeight: msg.VoteCommTreeAnchorHeight}
		}
		return nil
	}); err != nil {
		return err
	}

	var round *types.VoteRound
	if err := observation.observe("round_lookup", func() error {
		var err error
		round, err = k.GetVoteRound(kvStore, msg.VoteRoundId)
		return err
	}); err != nil {
		return fmt.Errorf("failed to look up round for reveal: %w", err)
	}
	if err := keeper.ValidateRevealSuite(round, msg); err != nil {
		return err
	}
	if round.CryptoSuite == types.CryptoSuiteP521 {
		return verifyRevealShareSuite1(msg, treeRoot, round, opts, observation)
	}

	if err := observation.observe("share_proof", func() error {
		return opts.ZKPVerifier.VerifyVoteShare(msg.Proof, zkp.VoteShareInputs{
			ShareNullifier:   msg.ShareNullifier,
			EncShare:         msg.EncShare,
			ProposalId:       msg.ProposalId,
			VoteDecision:     msg.VoteDecision,
			VoteRoundId:      msg.VoteRoundId,
			AnchorHeight:     msg.VoteCommTreeAnchorHeight,
			VoteCommTreeRoot: treeRoot,
		})
	}); err != nil {
		return fmt.Errorf("%w: vote share: %v", types.ErrInvalidProof, err)
	}

	return nil
}

// verifyRevealShareSuite1 verifies a suite 1 reveal: the bridge proof that
// (A, B) encrypts the value committed in P under the round's ea_pk, then
// ZKP3', which ties P and ct_digest(A, B) to a cast vote commitment. Both
// see the same message bytes.
func verifyRevealShareSuite1(msg *types.MsgRevealShare, treeRoot []byte, round *types.VoteRound, opts ValidateOpts, observation *verificationObservation) error {
	inputs := zkp.Suite1RevealInputs{
		ShareNullifier:   msg.ShareNullifier,
		ShareCommitment:  msg.ShareCommitment,
		Ciphertext:       msg.P521Ciphertext,
		ProposalId:       msg.ProposalId,
		VoteDecision:     msg.VoteDecision,
		VoteRoundId:      msg.VoteRoundId,
		VoteCommTreeRoot: treeRoot,
		RoundKey:         round.EaPk,
	}
	if err := observation.observe("bridge_proof", func() error {
		return opts.ZKPVerifier.VerifyBridge(msg.BridgeProof, inputs)
	}); err != nil {
		return fmt.Errorf("%w: bridge: %v", types.ErrInvalidProof, err)
	}
	if err := observation.observe("share_proof", func() error {
		return opts.ZKPVerifier.VerifyVoteShareSuite1(msg.Proof, inputs)
	}); err != nil {
		return fmt.Errorf("%w: vote share: %v", types.ErrInvalidProof, err)
	}
	return nil
}
