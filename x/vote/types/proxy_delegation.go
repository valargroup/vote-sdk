package types

import (
	errorsmod "cosmossdk.io/errors"
	"github.com/cosmos/cosmos-sdk/types/bech32"

	"github.com/valargroup/vote-sdk/internal/delegateid"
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

// DelegateAddressLen is the length of a delegate's account address.
const DelegateAddressLen = delegateid.AddressLen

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
// account name (contracts-v1 §2.5, delegateid.CheckHandle). A failure is
// ErrInvalidField.
func ValidateDelegateHandle(handle string) error {
	if err := delegateid.CheckHandle(handle); err != nil {
		return errorsmod.Wrap(ErrInvalidField, err.Error())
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

// ParseDelegateAddress decodes a delegate's account address in its canonical
// form (contracts-v1 §2.5, delegateid.ParseAddress). A failure is
// ErrInvalidField.
func ParseDelegateAddress(address string) ([]byte, error) {
	decoded, err := delegateid.ParseAddress(address)
	if err != nil {
		return nil, errorsmod.Wrap(ErrInvalidField, err.Error())
	}
	return decoded, nil
}

// FormatDelegateAddress returns the canonical bech32 form of a 20-byte
// account address under prefix sv.
func FormatDelegateAddress(address []byte) (string, error) {
	if len(address) != DelegateAddressLen {
		return "", errorsmod.Wrapf(ErrInvalidField, "address must be %d bytes, got %d", DelegateAddressLen, len(address))
	}
	return bech32.ConvertAndEncode(delegateid.AddressHRP, address)
}
