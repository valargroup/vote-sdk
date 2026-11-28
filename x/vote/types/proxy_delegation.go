package types

import (
	errorsmod "cosmossdk.io/errors"
	"github.com/cosmos/cosmos-sdk/types/bech32"
)

// MaxProxyDelegationDCs is the most DCs one 0x09 batch carries: one per DC
// slot (contracts-v1 §2.1, §10).
const MaxProxyDelegationDCs = 8

// ProxyDelegationVersion is capability field 4 once proxy delegation is
// enabled: tag 0x09 with 8 DC slots per registration, and the delegate
// messages (contracts-v1 §8). It is 0 while dormant.
const ProxyDelegationVersion uint32 = 1

// PoolProposalID is the proposal id of a pool share: a 0x04 reveal with it
// carries the delegate index d as its vote_decision and adds to Pool[d],
// TallyKey(round, 0, d) (contracts-v1 §3.2, §5.4, §10).
const PoolProposalID uint32 = 0

// ProxyMaxTreePosition is the largest leaf index any append may fill once
// proxy delegation is enabled, since every round's vote commitment tree has
// depth 24 (contracts-v1 §5.1 step 5).
const ProxyMaxTreePosition uint64 = 1<<24 - 1

// DelegateAddressHRP is the bech32 prefix of a delegate's account address,
// the chain's account prefix (contracts-v1 §2.5).
const DelegateAddressHRP = "sv"

// DelegateAddressLen is the length of a delegate's account address.
const DelegateAddressLen = 20

// MaxDelegates is the largest max_delegates the params accept, so the
// largest registry (contracts-v1 §2.5), the size routing at the tally
// transition is measured up to.
const MaxDelegates uint32 = 2000

// The status of a delegate entry (contracts-v1 §3.1). A live entry is ACTIVE
// or SUSPENDED; RETIRED is final.
const (
	DelegateStatusActive    uint32 = 0
	DelegateStatusSuspended uint32 = 1
	DelegateStatusRetired   uint32 = 2
)

// MaxDelegateStatusIndexes is the most entries one MsgSetDelegateStatus names
// (contracts-v1 §2.4).
const MaxDelegateStatusIndexes = 64

// The actions of MsgSetDelegateStatus (contracts-v1 §2.4).
const (
	DelegateStatusActionSuspend uint32 = 1
	DelegateStatusActionLift    uint32 = 2
	DelegateStatusActionRetire  uint32 = 3
)

// The public reason codes of MsgSetDelegateStatus (contracts-v1 §2.4).
const (
	DelegateStatusReasonImpersonation     uint32 = 1
	DelegateStatusReasonKeyLost           uint32 = 2
	DelegateStatusReasonLegal             uint32 = 3
	DelegateStatusReasonCoordinatorReview uint32 = 4
	DelegateStatusReasonOther             uint32 = 99
)

// MinProxyCoordinatorApprovals is the approval floor of contracts-v1 §5.5:
// proxy payloads and proxy round creation need max(2, threshold) distinct
// vote-manager approvals, so they never execute in the proposing tx.
const MinProxyCoordinatorApprovals uint32 = 2

// ValidateDelegateHandle checks that handle is the canonical form of an X
// account name (contracts-v1 §2.5): 1 to 15 bytes of [a-z0-9_]. A failure is
// ErrInvalidField.
func ValidateDelegateHandle(handle string) error {
	if n := len(handle); n == 0 || n > 15 {
		return errorsmod.Wrapf(ErrInvalidField, "handle must be 1..15 bytes, got %d", n)
	}
	for i := 0; i < len(handle); i++ {
		if c := handle[i]; !isLowerAlnum(c) && c != '_' {
			return errorsmod.Wrapf(ErrInvalidField, "handle %q is not canonical", handle)
		}
	}
	return nil
}

// ValidateDelegateProofID checks that proofID is the canonical id of an X
// post (contracts-v1 §2.5): 1 to 20 decimal digits with no leading zero. A
// failure is ErrInvalidField.
func ValidateDelegateProofID(proofID string) error {
	if n := len(proofID); n == 0 || n > 20 {
		return errorsmod.Wrapf(ErrInvalidField, "proof_id must be 1..20 bytes, got %d", n)
	}
	for i := 0; i < len(proofID); i++ {
		if c := proofID[i]; c < '0' || c > '9' {
			return errorsmod.Wrapf(ErrInvalidField, "proof_id %q is not canonical", proofID)
		}
	}
	if proofID[0] == '0' {
		return errorsmod.Wrapf(ErrInvalidField, "proof_id %q has a leading zero", proofID)
	}
	return nil
}

// ParseDelegateAddress decodes a delegate's account address
// (contracts-v1 §2.5): classic bech32 with HRP sv over exactly 20 bytes, in
// its canonical lowercase form. A failure is ErrInvalidField.
func ParseDelegateAddress(address string) ([]byte, error) {
	hrp, decoded, err := bech32.DecodeAndConvert(address)
	if err != nil {
		return nil, errorsmod.Wrapf(ErrInvalidField, "address %q is not bech32: %v", address, err)
	}
	if hrp != DelegateAddressHRP || len(decoded) != DelegateAddressLen {
		return nil, errorsmod.Wrapf(ErrInvalidField, "address %q must be %d bytes under prefix %s", address, DelegateAddressLen, DelegateAddressHRP)
	}
	if canonical, err := FormatDelegateAddress(decoded); err != nil || canonical != address {
		return nil, errorsmod.Wrapf(ErrInvalidField, "address %q is not in canonical lowercase form", address)
	}
	return decoded, nil
}

// FormatDelegateAddress returns the canonical bech32 form of a 20-byte
// account address under prefix sv.
func FormatDelegateAddress(address []byte) (string, error) {
	if len(address) != DelegateAddressLen {
		return "", errorsmod.Wrapf(ErrInvalidField, "address must be %d bytes, got %d", DelegateAddressLen, len(address))
	}
	return bech32.ConvertAndEncode(DelegateAddressHRP, address)
}

// isLowerAlnum reports whether c is in [a-z0-9].
func isLowerAlnum(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= '0' && c <= '9'
}
