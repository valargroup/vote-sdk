package types

import (
	"hash"

	errorsmod "cosmossdk.io/errors"
	"golang.org/x/crypto/blake2b"
)

// ProxyDelegationBatchSighashDomain is D1's digest domain
// (docs/proxy-delegation/contracts-v1.md §4). Domains are hashed raw, without
// a length prefix, so every SVOTE_ domain must stay prefix-free (§4.3).
const ProxyDelegationBatchSighashDomain = "SVOTE_PROXY_DELEGATION_BATCH_SIGHASH_V1"

// ComputeProxyDelegationBatchSighash returns D1, which every DC's
// vote_auth_sig signs (contracts-v1 §4.1):
//
//	BLAKE2b-256(domain || lp8(chain_id) || vote_round_id
//	  || u64(anchor_height) || u64(expiry_height)
//	  || u8(has_registration) || [registration van_cmx]
//	  || u32(n) || for each DC i: u32(i) || r_vpk || van_nullifier
//	     || vote_authority_note_new || DC || dc_slot_nullifier)
//
// Integers are little-endian in zeroed 32-byte slots. Every byte field must
// be exactly 32 bytes; any other length is ErrInvalidField. A DC's proof and
// signature are not bound.
func ComputeProxyDelegationBatchSighash(chainID string, msg *MsgProxyDelegationBatch) ([]byte, error) {
	return computeProxyDelegationBatchSighash(chainID, msg, msg.GetExpiryHeight())
}

// ComputeProxyDelegationBatchDigest returns batch_digest, D1 computed with
// expiry_height = 0 (contracts-v1 §4.1). It identifies the batch, so every
// re-signed attempt of one batch shares it.
func ComputeProxyDelegationBatchDigest(chainID string, msg *MsgProxyDelegationBatch) ([]byte, error) {
	return computeProxyDelegationBatchSighash(chainID, msg, 0)
}

// computeProxyDelegationBatchSighash returns D1 of msg with expiryHeight in
// place of msg's own; see ComputeProxyDelegationBatchSighash.
func computeProxyDelegationBatchSighash(chainID string, msg *MsgProxyDelegationBatch, expiryHeight uint64) ([]byte, error) {
	h, err := newProxyDigest(ProxyDelegationBatchSighashDomain, chainID)
	if err != nil {
		return nil, err
	}
	if err := writeExact32(h, "vote_round_id", msg.GetVoteRoundId()); err != nil {
		return nil, err
	}
	writeU64As32(h, msg.GetVoteCommTreeAnchorHeight())
	writeU64As32(h, expiryHeight)
	if registration := msg.GetRegistration(); registration != nil {
		writeU8(h, 1)
		if err := writeExact32(h, "registration.van_cmx", registration.GetVanCmx()); err != nil {
			return nil, err
		}
	} else {
		writeU8(h, 0)
	}
	writeU32As32(h, uint32(len(msg.GetDcs())))
	for i, dc := range msg.GetDcs() {
		writeU32As32(h, uint32(i))
		for _, field := range [...]struct {
			name  string
			value []byte
		}{
			{"r_vpk", dc.GetRVpk()},
			{"van_nullifier", dc.GetVanNullifier()},
			{"vote_authority_note_new", dc.GetVoteAuthorityNoteNew()},
			{"proxy_delegation_commitment", dc.GetProxyDelegationCommitment()},
			{"dc_slot_nullifier", dc.GetDcSlotNullifier()},
		} {
			if err := writeExact32(h, field.name, field.value); err != nil {
				return nil, errorsmod.Wrapf(err, "dcs[%d]", i)
			}
		}
	}
	return h.Sum(nil), nil
}

// newProxyDigest starts a contracts-v1 §4 digest: unkeyed BLAKE2b-256 over
// the raw domain, then lp8(chain_id).
func newProxyDigest(domain, chainID string) (hash.Hash, error) {
	h, _ := blake2b.New256(nil)
	h.Write([]byte(domain))
	if err := writeLP8(h, "chain_id", []byte(chainID)); err != nil {
		return nil, err
	}
	return h, nil
}
