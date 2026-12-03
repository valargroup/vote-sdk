package keeper

import (
	"context"
	"fmt"

	"cosmossdk.io/core/store"

	"github.com/mikelodder7/curvey"

	"github.com/valargroup/vote-sdk/crypto/elgamal"
	"github.com/valargroup/vote-sdk/crypto/p521"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// ---------------------------------------------------------------------------
// Tally accumulation (ElGamal ciphertext homomorphic add)
// ---------------------------------------------------------------------------

// GetTally returns the accumulated ciphertext tally for a (round, proposal, decision) tuple.
// Returns nil if no tally exists for this tuple.
func (k *Keeper) GetTally(kvStore store.KVStore, roundID []byte, proposalID, decision uint32) ([]byte, error) {
	key, err := types.TallyKey(roundID, proposalID, decision)
	if err != nil {
		return nil, err
	}
	bz, err := kvStore.Get(key)
	if err != nil {
		return nil, err
	}
	return bz, nil // nil means no tally yet
}

// AddToTally accumulates an ElGamal ciphertext (encShareBytes, 64 bytes) into
// the tally for a (round, proposal, decision) tuple using HomomorphicAdd.
func (k *Keeper) AddToTally(kvStore store.KVStore, roundID []byte, proposalID, decision uint32, encShareBytes []byte) error {
	key, err := types.TallyKey(roundID, proposalID, decision)
	if err != nil {
		return err
	}
	existing, err := kvStore.Get(key)
	if err != nil {
		return err
	}

	if existing == nil {
		// First share: validate it is a well-formed ElGamal ciphertext before
		// storing. Subsequent additions go through UnmarshalCiphertext anyway,
		// but skipping this check on the first share would leave a malformed
		// baseline in the KV store that breaks all later accumulations.
		share, err := elgamal.UnmarshalCiphertext(encShareBytes)
		if err != nil {
			return fmt.Errorf("failed to unmarshal first enc_share: %w", err)
		}
		if err := validateNonIdentityCiphertext("first enc_share", share); err != nil {
			return err
		}
		return kvStore.Set(key, encShareBytes)
	}

	// Deserialize both, HomomorphicAdd, serialize result.
	acc, err := elgamal.UnmarshalCiphertext(existing)
	if err != nil {
		return fmt.Errorf("failed to unmarshal accumulator: %w", err)
	}
	share, err := elgamal.UnmarshalCiphertext(encShareBytes)
	if err != nil {
		return fmt.Errorf("failed to unmarshal enc_share: %w", err)
	}
	if err := validateNonIdentityCiphertext("enc_share", share); err != nil {
		return err
	}
	result := elgamal.HomomorphicAdd(acc, share)
	if err := validateNonIdentityCiphertext("accumulated tally", result); err != nil {
		return err
	}
	resultBytes, err := elgamal.MarshalCiphertext(result)
	if err != nil {
		return fmt.Errorf("failed to marshal accumulated ciphertext: %w", err)
	}
	return kvStore.Set(key, resultBytes)
}

// AddToTallySuite1 adds a suite 1 share (A, B), 134 bytes, to its
// (round, proposal, decision) accumulator. The first share creates the
// accumulator, so accumulators start absent rather than as the identity. A
// sum that reaches the identity is stored with the p521.MarshalAccumulator
// sentinel; it never fails the reveal.
func (k *Keeper) AddToTallySuite1(kvStore store.KVStore, roundID []byte, proposalID, decision uint32, ciphertext []byte) error {
	share, err := p521.UnmarshalCiphertext(ciphertext)
	if err != nil {
		return fmt.Errorf("%w: p521_ciphertext: %v", types.ErrInvalidP521Point, err)
	}
	key, err := types.TallyKey(roundID, proposalID, decision)
	if err != nil {
		return err
	}
	existing, err := kvStore.Get(key)
	if err != nil {
		return err
	}
	if existing == nil {
		return kvStore.Set(key, ciphertext)
	}
	acc, err := p521.UnmarshalAccumulator(existing)
	if err != nil {
		return fmt.Errorf("failed to unmarshal suite 1 accumulator: %w", err)
	}
	return kvStore.Set(key, p521.MarshalAccumulator(p521.HomomorphicAdd(acc, share)))
}

func validateNonIdentityCiphertext(label string, ct *elgamal.Ciphertext) error {
	if ct == nil || ct.C1 == nil || ct.C2 == nil {
		return fmt.Errorf("%s has nil ciphertext point", label)
	}
	if ct.C1.IsIdentity() {
		return fmt.Errorf("%s C1 must not be the identity point", label)
	}
	if ct.C2.IsIdentity() {
		return fmt.Errorf("%s C2 must not be the identity point", label)
	}
	return nil
}

// GetProposalTally returns all tallied ciphertexts for a (round, proposal) pair,
// keyed by decision ID. Iterates over the tally prefix
// 0x05 || round_id || proposal_id to collect all decision → ciphertext entries.
func (k *Keeper) GetProposalTally(kvStore store.KVStore, roundID []byte, proposalID uint32) (map[uint32][]byte, error) {
	prefix, err := types.TallyPrefixForProposal(roundID, proposalID)
	if err != nil {
		return nil, err
	}
	end := types.PrefixEndBytes(prefix)

	iter, err := kvStore.Iterator(prefix, end)
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	tally := make(map[uint32][]byte)
	for ; iter.Valid(); iter.Next() {
		key := iter.Key()
		val := iter.Value()

		// The decision is the last 4 bytes of the key.
		if len(key) < 4 {
			continue
		}
		decision := getUint32BE(key[len(key)-4:])
		// Store the raw ciphertext bytes.
		ct := make([]byte, len(val))
		copy(ct, val)
		tally[decision] = ct
	}

	return tally, nil
}

// ---------------------------------------------------------------------------
// Share count tracking (incremented by RevealShare, read by VoteSummary)
// ---------------------------------------------------------------------------

// IncrementShareCount atomically increments the share reveal count for a
// (round, proposal, decision) tuple. If no count exists yet, writes 1.
func (k *Keeper) IncrementShareCount(kvStore store.KVStore, roundID []byte, proposalID, decision uint32) error {
	key, err := types.ShareCountKey(roundID, proposalID, decision)
	if err != nil {
		return err
	}
	bz, err := kvStore.Get(key)
	if err != nil {
		return err
	}
	var count uint64
	if len(bz) == 8 {
		count = getUint64BE(bz)
	}
	count++
	val := make([]byte, 8)
	putUint64BE(val, count)
	return kvStore.Set(key, val)
}

// GetShareCount returns the number of shares revealed for a (round, proposal, decision) tuple.
// Returns 0 if no shares have been revealed.
func (k *Keeper) GetShareCount(kvStore store.KVStore, roundID []byte, proposalID, decision uint32) (uint64, error) {
	key, err := types.ShareCountKey(roundID, proposalID, decision)
	if err != nil {
		return 0, err
	}
	bz, err := kvStore.Get(key)
	if err != nil {
		return 0, err
	}
	if len(bz) < 8 {
		return 0, nil
	}
	return getUint64BE(bz), nil
}

// GetVoteSummary builds a denormalized QueryVoteSummaryResponse for a vote round,
// including proposals with option metadata, ballot counts, and (if finalized) totals.
func (k *Keeper) GetVoteSummary(kvStore store.KVStore, roundID []byte) (*types.QueryVoteSummaryResponse, error) {
	round, err := k.GetVoteRound(kvStore, roundID)
	if err != nil {
		return nil, err
	}

	proposals := make([]*types.ProposalSummary, len(round.Proposals))

	// If finalized, pre-load all tally results for this round.
	var tallyResults map[uint64]*types.TallyResult // key: (proposalID<<32)|decision
	if round.Status == types.SessionStatus_SESSION_STATUS_FINALIZED {
		results, err := k.GetAllTallyResults(kvStore, roundID)
		if err != nil {
			return nil, err
		}
		tallyResults = make(map[uint64]*types.TallyResult, len(results))
		for _, r := range results {
			key := uint64(r.ProposalId)<<32 | uint64(r.VoteDecision)
			tallyResults[key] = r
		}
	}

	for i, prop := range round.Proposals {
		options := make([]*types.OptionSummary, len(prop.Options))
		for j, opt := range prop.Options {
			count, err := k.GetShareCount(kvStore, roundID, prop.Id, opt.Index)
			if err != nil {
				return nil, err
			}
			os := &types.OptionSummary{
				Index:       opt.Index,
				Label:       opt.Label,
				BallotCount: count,
				Description: opt.Description,
			}
			if tallyResults != nil {
				key := uint64(prop.Id)<<32 | uint64(opt.Index)
				if tr, ok := tallyResults[key]; ok {
					os.TotalValue = tr.TotalValue
				}
			}
			options[j] = os
		}
		proposals[i] = &types.ProposalSummary{
			Id:          prop.Id,
			Title:       prop.Title,
			Description: prop.Description,
			Options:     options,
		}
	}

	return &types.QueryVoteSummaryResponse{
		VoteRoundId: round.VoteRoundId,
		Status:      round.Status,
		Description: round.Description,
		VoteEndTime: round.VoteEndTime,
		Proposals:   proposals,
	}, nil
}

// ---------------------------------------------------------------------------
// Tally result storage (written by MsgSubmitTally, read by TallyResults query)
// ---------------------------------------------------------------------------

// SetTallyResult stores a finalized tally result for one (round, proposal, decision) tuple.
func (k *Keeper) SetTallyResult(kvStore store.KVStore, result *types.TallyResult) error {
	bz, err := marshal(result)
	if err != nil {
		return err
	}
	key, err := types.TallyResultKey(result.VoteRoundId, result.ProposalId, result.VoteDecision)
	if err != nil {
		return err
	}
	return kvStore.Set(key, bz)
}

// GetTallyResult retrieves a finalized tally result for one (round, proposal, decision) tuple.
func (k *Keeper) GetTallyResult(kvStore store.KVStore, roundID []byte, proposalID, decision uint32) (*types.TallyResult, error) {
	key, err := types.TallyResultKey(roundID, proposalID, decision)
	if err != nil {
		return nil, err
	}
	bz, err := kvStore.Get(key)
	if err != nil {
		return nil, err
	}
	if bz == nil {
		return nil, nil
	}
	var result types.TallyResult
	if err := unmarshal(bz, &result); err != nil {
		return nil, err
	}
	return &result, nil
}

// GetAllTallyResults retrieves all finalized tally results for a vote round.
// Results are returned in key order (proposal_id, then decision).
func (k *Keeper) GetAllTallyResults(kvStore store.KVStore, roundID []byte) ([]*types.TallyResult, error) {
	prefix, err := types.TallyResultPrefixForRound(roundID)
	if err != nil {
		return nil, err
	}
	end := types.PrefixEndBytes(prefix)

	iter, err := kvStore.Iterator(prefix, end)
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	var results []*types.TallyResult
	for ; iter.Valid(); iter.Next() {
		var result types.TallyResult
		if err := unmarshal(iter.Value(), &result); err != nil {
			return nil, err
		}
		results = append(results, &result)
	}
	return results, nil
}

// ---------------------------------------------------------------------------
// Tally completeness
// ---------------------------------------------------------------------------

// CollectNonEmptyAccumulators returns the set of (proposalID, decision) pairs
// that have non-empty tally accumulators for the given round. Used by
// SubmitTally and ProcessProposal to verify that a tally submission covers
// every accumulator — preventing a malicious proposer from finalizing a
// round with missing entries.
func (k *Keeper) CollectNonEmptyAccumulators(kvStore store.KVStore, round *types.VoteRound) (map[[2]uint32]bool, error) {
	result := make(map[[2]uint32]bool)
	for _, proposal := range round.Proposals {
		tallyMap, err := k.GetProposalTally(kvStore, round.VoteRoundId, proposal.Id)
		if err != nil {
			return nil, err
		}
		for decision := range tallyMap {
			result[[2]uint32{proposal.Id, decision}] = true
		}
	}
	return result, nil
}

// ValidateTallyCompleteness checks that a set of tally entries covers every
// non-empty accumulator in the round. Returns ErrTallyMismatch with the
// first missing (proposal, decision) pair if incomplete.
func (k *Keeper) ValidateTallyCompleteness(kvStore store.KVStore, round *types.VoteRound, entries []*types.TallyEntry) error {
	expected, err := k.CollectNonEmptyAccumulators(kvStore, round)
	if err != nil {
		return fmt.Errorf("failed to enumerate accumulators: %w", err)
	}

	covered := make(map[[2]uint32]bool, len(entries))
	for _, e := range entries {
		covered[[2]uint32{e.ProposalId, e.VoteDecision}] = true
	}
	for key := range expected {
		if !covered[key] {
			return fmt.Errorf("%w: missing entry for accumulator (proposal=%d, decision=%d)",
				types.ErrTallyMismatch, key[0], key[1])
		}
	}
	return nil
}

// ValidatePartialDecryptionCompleteness checks that one validator's partial
// decryption submission covers every non-empty accumulator in the round.
// Ensures that the submission contains a partial decryption for every non-empty accumulator.
// Note: this check should be present in ProcessProposal to prevent a malicious proposer from submitting an incomplete partial decryption.
// Additionally, this check is used by SubmitPartialDecryption to ensure that the submission contains a partial decryption for every non-empty accumulator.
func (k *Keeper) ValidatePartialDecryptionCompleteness(kvStore store.KVStore, round *types.VoteRound, entries []*types.PartialDecryptionEntry) error {
	expected, err := k.CollectNonEmptyAccumulators(kvStore, round)
	if err != nil {
		return fmt.Errorf("failed to enumerate accumulators: %w", err)
	}

	covered := make(map[[2]uint32]bool, len(entries))
	for _, e := range entries {
		covered[[2]uint32{e.ProposalId, e.VoteDecision}] = true
	}
	for key := range expected {
		if !covered[key] {
			return fmt.Errorf("%w: missing partial decryption for accumulator (proposal=%d, decision=%d)",
				types.ErrInvalidField, key[0], key[1])
		}
	}
	return nil
}

// ValidatedPartialDecryptionEntry carries decoded entry data reused by
// SubmitPartialDecryption's DLEQ verification.
type ValidatedPartialDecryptionEntry struct {
	Entry          *types.PartialDecryptionEntry
	PartialDecrypt curvey.Point
	Accumulator    *elgamal.Ciphertext
}

// ValidatePartialDecryptionEntries checks entry shape, bounds, accumulator
// existence, and completeness for one partial decryption submission.
// This check should be present in ProcessProposal to prevent a malicious proposer from submitting an incomplete partial decryption.
func (k *Keeper) ValidatePartialDecryptionEntries(kvStore store.KVStore, round *types.VoteRound, entries []*types.PartialDecryptionEntry) error {
	var err error
	if round.CryptoSuite == types.CryptoSuiteP521 {
		_, err = k.ValidateAndDecodeSuite1PartialEntries(kvStore, round, entries)
	} else {
		_, err = k.ValidateAndDecodePartialDecryptionEntries(kvStore, round, entries)
	}
	return err
}

// ValidateAndDecodePartialDecryptionEntries validates one partial decryption
// submission and returns the decoded points needed for DLEQ verification.
// This check should be present in SubmitPartialDecryption to ensure that the submission contains a partial decryption for every non-empty accumulator.
// It returns the decoded points needed for DLEQ verification.
func (k *Keeper) ValidateAndDecodePartialDecryptionEntries(
	kvStore store.KVStore,
	round *types.VoteRound,
	entries []*types.PartialDecryptionEntry,
) ([]ValidatedPartialDecryptionEntry, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("%w: entries cannot be empty", types.ErrInvalidField)
	}

	// Ensures that the submission contains a partial decryption for every non-empty accumulator.
	if err := k.ValidatePartialDecryptionCompleteness(kvStore, round, entries); err != nil {
		return nil, err
	}

	validated := make([]ValidatedPartialDecryptionEntry, 0, len(entries))
	for i, entry := range entries {
		Di, err := elgamal.UnmarshalPoint(entry.PartialDecrypt)
		if err != nil {
			return nil, fmt.Errorf("%w: entry[%d] partial_decrypt is not a valid Pallas point: %v",
				types.ErrInvalidField, i, err)
		}
		if err := ValidateEntryBounds(round, entry.ProposalId, entry.VoteDecision); err != nil {
			return nil, fmt.Errorf("entry[%d]: %w", i, err)
		}
		accBytes, err := k.GetTally(kvStore, round.VoteRoundId, entry.ProposalId, entry.VoteDecision)
		if err != nil {
			return nil, fmt.Errorf("entry[%d]: failed to load tally accumulator: %w", i, err)
		}
		if accBytes == nil {
			return nil, fmt.Errorf("%w: entry[%d] no accumulator for (proposal=%d, decision=%d)",
				types.ErrInvalidField, i, entry.ProposalId, entry.VoteDecision)
		}
		ct, err := elgamal.UnmarshalCiphertext(accBytes)
		if err != nil {
			return nil, fmt.Errorf("entry[%d]: failed to unmarshal accumulator: %w", i, err)
		}
		validated = append(validated, ValidatedPartialDecryptionEntry{
			Entry:          entry,
			PartialDecrypt: Di,
			Accumulator:    ct,
		})
	}

	return validated, nil
}

// ---------------------------------------------------------------------------
// Tally validation helpers
// ---------------------------------------------------------------------------

// ValidateRoundForTally checks that a vote round exists and is in TALLYING state.
func (k *Keeper) ValidateRoundForTally(ctx context.Context, roundID []byte) error {
	kvStore := k.OpenKVStore(ctx)
	round, err := k.GetVoteRound(kvStore, roundID)
	if err != nil {
		return err // wraps ErrRoundNotFound if missing
	}

	if round.Status != types.SessionStatus_SESSION_STATUS_TALLYING {
		return fmt.Errorf("%w: status is %s", types.ErrRoundNotTallying, round.Status)
	}

	return nil
}
