package keeper

import (
	"fmt"

	"cosmossdk.io/core/store"

	"github.com/valargroup/vote-sdk/crypto/p521"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// Suite 1 (P-521) tally. Accumulators hold (sum A, sum B) in the
// p521.MarshalAccumulator encoding, partial decryptions are D_i = [s_i]A with
// a P-521 DLEQ proof, and the total V satisfies sum B - [s]A == [V]G'. An
// accumulator whose A sums to the identity has identity partials, stored as
// 67 zero bytes with no DLEQ proof.

// Suite1PartialEntry is one decoded suite 1 partial decryption together with
// the accumulator it decrypts.
type Suite1PartialEntry struct {
	Entry       *types.PartialDecryptionEntry
	D           *p521.Point
	Accumulator *p521.Ciphertext
}

// DecodeSuite1Commitments decodes a suite 1 round's Feldman commitments.
func DecodeSuite1Commitments(raw [][]byte) ([]*p521.Point, error) {
	if len(raw) == 0 {
		return nil, fmt.Errorf("empty feldman commitments")
	}
	pts := make([]*p521.Point, len(raw))
	for i, b := range raw {
		pt, err := new(p521.Point).SetBytes(b)
		if err != nil {
			return nil, fmt.Errorf("feldman commitment %d: %w", i, err)
		}
		pts[i] = pt
	}
	return pts, nil
}

// ValidateAndDecodeSuite1PartialEntries is the suite 1 counterpart of
// ValidateAndDecodePartialDecryptionEntries: the submission must cover every
// non-empty accumulator, stay in bounds, and give D_i in the stored encoding.
// An identity A must come with an identity D_i and an empty proof.
func (k *Keeper) ValidateAndDecodeSuite1PartialEntries(
	kvStore store.KVStore,
	round *types.VoteRound,
	entries []*types.PartialDecryptionEntry,
) ([]Suite1PartialEntry, error) {
	if len(entries) == 0 {
		return nil, fmt.Errorf("%w: entries cannot be empty", types.ErrInvalidField)
	}
	if err := k.ValidatePartialDecryptionCompleteness(kvStore, round, entries); err != nil {
		return nil, err
	}
	decoded := make([]Suite1PartialEntry, 0, len(entries))
	for i, entry := range entries {
		if err := ValidateEntryBounds(round, entry.ProposalId, entry.VoteDecision); err != nil {
			return nil, fmt.Errorf("entry[%d]: %w", i, err)
		}
		d, err := p521.UnmarshalStatePoint(entry.PartialDecrypt)
		if err != nil {
			return nil, fmt.Errorf("%w: entry[%d] partial_decrypt: %v", types.ErrInvalidP521Point, i, err)
		}
		accBytes, err := k.GetTally(kvStore, round.VoteRoundId, entry.ProposalId, entry.VoteDecision)
		if err != nil {
			return nil, fmt.Errorf("entry[%d]: failed to load tally accumulator: %w", i, err)
		}
		if accBytes == nil {
			return nil, fmt.Errorf("%w: entry[%d] no accumulator for (proposal=%d, decision=%d)",
				types.ErrInvalidField, i, entry.ProposalId, entry.VoteDecision)
		}
		acc, err := p521.UnmarshalAccumulator(accBytes)
		if err != nil {
			return nil, fmt.Errorf("entry[%d]: failed to unmarshal accumulator: %w", i, err)
		}
		if acc.A.IsIdentity() && (!d.IsIdentity() || len(entry.DleqProof) != 0) {
			return nil, fmt.Errorf("%w: entry[%d] an identity A needs an identity partial and no proof",
				types.ErrInvalidField, i)
		}
		decoded = append(decoded, Suite1PartialEntry{Entry: entry, D: d, Accumulator: acc})
	}
	return decoded, nil
}

// VerifySuite1PartialDLEQs checks each entry's DLEQ proof that
// log_G'(VK_i) == log_A(D_i), with VK_i derived from the round's combined
// Feldman commitments. Identity-A entries have no proof to check.
func VerifySuite1PartialDLEQs(round *types.VoteRound, validatorIndex uint32, entries []Suite1PartialEntry) error {
	commitments, err := DecodeSuite1Commitments(round.FeldmanCommitments)
	if err != nil {
		return fmt.Errorf("%w: %v", types.ErrInvalidField, err)
	}
	vk, err := p521.EvalCommitmentPolynomial(commitments, int(validatorIndex))
	if err != nil {
		return fmt.Errorf("%w: failed to derive VK_%d: %v", types.ErrInvalidField, validatorIndex, err)
	}
	for i, e := range entries {
		if e.Accumulator.A.IsIdentity() {
			continue
		}
		if err := p521.VerifyPartialDecryptDLEQ(e.Entry.DleqProof, vk, e.Accumulator.A, e.D); err != nil {
			return fmt.Errorf("%w: entry[%d] DLEQ verification failed for validator %d: %v",
				types.ErrInvalidField, i, validatorIndex, err)
		}
	}
	return nil
}

// Suite1Accumulator is one non-empty accumulator with the stored partial
// decryptions of it, ordered by validator index.
type Suite1Accumulator struct {
	ProposalID   uint32
	VoteDecision uint32
	Ciphertext   *p521.Ciphertext
	Partials     []p521.PartialDecryption
}

// LoadSuite1Accumulators decodes every non-empty accumulator of a suite 1
// round with its stored partial decryptions. Partials were DLEQ-checked when
// they were stored.
func (k *Keeper) LoadSuite1Accumulators(kvStore store.KVStore, round *types.VoteRound) ([]Suite1Accumulator, error) {
	pdMap, err := k.GetPartialDecryptionsForRound(kvStore, round.VoteRoundId)
	if err != nil {
		return nil, fmt.Errorf("failed to load partial decryptions: %w", err)
	}
	var accs []Suite1Accumulator
	for _, proposal := range round.Proposals {
		tallyMap, err := k.GetProposalTally(kvStore, round.VoteRoundId, proposal.Id)
		if err != nil {
			return nil, err
		}
		for decision, raw := range tallyMap {
			ct, err := p521.UnmarshalAccumulator(raw)
			if err != nil {
				return nil, fmt.Errorf("accumulator (proposal=%d, decision=%d): %w", proposal.Id, decision, err)
			}
			stored := pdMap[AccumulatorKey(proposal.Id, decision)]
			partials := make([]p521.PartialDecryption, len(stored))
			for i, pd := range stored {
				d, err := p521.UnmarshalStatePoint(pd.PartialDecrypt)
				if err != nil {
					return nil, fmt.Errorf("partial from validator %d: %w", pd.ValidatorIndex, err)
				}
				partials[i] = p521.PartialDecryption{Index: int(pd.ValidatorIndex), D: d}
			}
			accs = append(accs, Suite1Accumulator{
				ProposalID:   proposal.Id,
				VoteDecision: decision,
				Ciphertext:   ct,
				Partials:     partials,
			})
		}
	}
	return accs, nil
}

// Suite1ValuePoints returns sum B - [s]A, which equals [V]G' for each
// accumulator's total V. It Lagrange-combines the first t partials of every
// accumulator, spread across cores; any t valid partials give the same [s]A.
func Suite1ValuePoints(accs []Suite1Accumulator, threshold int) ([]*p521.Point, error) {
	batch := make([][]p521.PartialDecryption, len(accs))
	for i, acc := range accs {
		if len(acc.Partials) < threshold {
			return nil, fmt.Errorf("accumulator (proposal=%d, decision=%d) has %d partials, need %d",
				acc.ProposalID, acc.VoteDecision, len(acc.Partials), threshold)
		}
		batch[i] = acc.Partials[:threshold]
	}
	combined, err := p521.CombinePartialsBatch(batch, threshold)
	if err != nil {
		return nil, err
	}
	points := make([]*p521.Point, len(accs))
	for i, sA := range combined {
		points[i] = new(p521.Point).Sub(accs[i].Ciphertext.B, sA)
	}
	return points, nil
}

// VerifySuite1Tally checks a suite 1 MsgSubmitTally: every entry is in
// bounds, below the BSGS bound, and either has no accumulator and a zero
// total or satisfies sum B - [s]A == [V]G'.
func (k *Keeper) VerifySuite1Tally(kvStore store.KVStore, round *types.VoteRound, entries []*types.TallyEntry) error {
	accs, err := k.LoadSuite1Accumulators(kvStore, round)
	if err != nil {
		return err
	}
	points, err := Suite1ValuePoints(accs, int(round.Threshold))
	if err != nil {
		return fmt.Errorf("%w: %v", types.ErrTallyMismatch, err)
	}
	byKey := make(map[uint64]*p521.Point, len(accs))
	for i, acc := range accs {
		byKey[AccumulatorKey(acc.ProposalID, acc.VoteDecision)] = points[i]
	}
	for i, entry := range entries {
		if err := ValidateEntryBounds(round, entry.ProposalId, entry.VoteDecision); err != nil {
			return fmt.Errorf("entry[%d]: %w", i, err)
		}
		if entry.TotalValue >= p521.BSGSBound {
			return fmt.Errorf("%w: entry[%d] total_value %d exceeds BSGS bound %d",
				types.ErrTallyMismatch, i, entry.TotalValue, p521.BSGSBound)
		}
		vG, ok := byKey[AccumulatorKey(entry.ProposalId, entry.VoteDecision)]
		if !ok {
			if entry.TotalValue != 0 {
				return fmt.Errorf("%w: entry[%d] claims value %d but no accumulator exists",
					types.ErrTallyMismatch, i, entry.TotalValue)
			}
			continue
		}
		if vG.Equal(p521.ValuePoint(entry.TotalValue)) != 1 {
			return fmt.Errorf("%w: entry[%d] sum B - combined partial != total_value*G'",
				types.ErrTallyMismatch, i)
		}
	}
	return nil
}
