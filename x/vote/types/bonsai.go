package types

import (
	"fmt"

	"golang.org/x/crypto/blake2b"
)

// BonsaiDelegationDomain separates the message tag of MsgDelegateBonsai from that of any
// other message that may carry the same proof later.
const BonsaiDelegationDomain = "SVOTE_DELEGATE_BONSAI_V1"

// ComputeBonsaiDelegationTag returns the message tag the proof of msg must commit to:
// BLAKE2b-256 over the domain, vote_round_id, bonsai_nullifier and van_cmx, with the top two
// bits cleared so that it is a canonical Pallas Fp element.
func ComputeBonsaiDelegationTag(msg *MsgDelegateBonsai) []byte {
	h, _ := blake2b.New256(nil)
	h.Write([]byte(BonsaiDelegationDomain))
	write32(h, msg.VoteRoundId)
	write32(h, msg.BonsaiNullifier)
	write32(h, msg.VanCmx)
	tag := h.Sum(nil)
	tag[31] &= 0x3f
	return tag
}

// ValidateBasic performs stateless validation for MsgDelegateBonsai.
func (msg *MsgDelegateBonsai) ValidateBasic() error {
	if len(msg.VoteRoundId) != RoundIDLen {
		return fmt.Errorf("%w: vote_round_id must be exactly %d bytes, got %d", ErrInvalidField, RoundIDLen, len(msg.VoteRoundId))
	}
	if len(msg.BonsaiNullifier) != 32 {
		return fmt.Errorf("%w: bonsai_nullifier must be 32 bytes, got %d", ErrInvalidField, len(msg.BonsaiNullifier))
	}
	if len(msg.VanCmx) != 32 {
		return fmt.Errorf("%w: van_cmx must be 32 bytes, got %d", ErrInvalidField, len(msg.VanCmx))
	}
	if len(msg.Proof) == 0 || len(msg.Proof) > MaxBonsaiProofSize {
		return fmt.Errorf("%w: proof must be 1..%d bytes, got %d", ErrInvalidField, MaxBonsaiProofSize, len(msg.Proof))
	}
	return nil
}

// GetNullifiers returns the nullifier of a MsgDelegateBonsai.
func (msg *MsgDelegateBonsai) GetNullifiers() [][]byte { return [][]byte{msg.BonsaiNullifier} }

// GetNullifierType returns NullifierTypeBonsai for MsgDelegateBonsai.
func (msg *MsgDelegateBonsai) GetNullifierType() NullifierType { return NullifierTypeBonsai }

// AcceptsTallyingRound returns false: delegating requires ACTIVE status.
func (msg *MsgDelegateBonsai) AcceptsTallyingRound() bool { return false }
