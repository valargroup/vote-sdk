package types

import (
	"fmt"

	errorsmod "cosmossdk.io/errors"
)

// ValidateProxyDelegationParams applies the stateless rules of
// MsgSetProxyDelegationParams (docs/proxy-delegation/contracts-v1.md §2.5) to
// registry params: max_delegates is at most MaxDelegates, else
// ErrInvalidProxyParams (§6). nil is the zero value, which is valid.
func ValidateProxyDelegationParams(params *ProxyDelegationParams) error {
	if maxDelegates := params.GetMaxDelegates(); maxDelegates > MaxDelegates {
		return errorsmod.Wrapf(ErrInvalidProxyParams, "max_delegates must be at most %d, got %d", MaxDelegates, maxDelegates)
	}
	return nil
}

// ValidateProxyRegistryGenesis checks the delegate registry of a genesis
// state, the entries and the params, against contracts-v1 §9: indices run
// 1..N with no gaps (the p=0 reveal check d < next_index assumes it), every
// address is 20 bytes, and no two live entries share a handle or an address,
// so the 0x1A 0x02 and 0x1A 0x03 records import rebuilds agree with the
// entries. It also rejects any entry a registration could not have written.
func ValidateProxyRegistryGenesis(gs *GenesisState) error {
	if err := ValidateProxyDelegationParams(gs.GetProxyParams()); err != nil {
		return errorsmod.Wrap(err, "proxy_params")
	}
	entries := gs.GetProxyDelegates()
	if uint64(len(entries)) > uint64(MaxDelegates) {
		return fmt.Errorf("proxy_delegates has %d entries, more than %d", len(entries), MaxDelegates)
	}
	n := uint32(len(entries))

	seenIndices := make(map[uint32]struct{}, len(entries))
	liveAddresses := make(map[string]struct{}, len(entries))
	liveHandles := make(map[string]struct{}, len(entries))
	for i, entry := range entries {
		if entry == nil {
			return fmt.Errorf("proxy_delegates[%d] cannot be nil", i)
		}
		// N distinct indices in 1..N are exactly 1..N.
		if entry.Index == 0 || entry.Index > n {
			return fmt.Errorf("proxy_delegates[%d].index %d is outside 1..%d; indices must run 1..N with no gaps", i, entry.Index, n)
		}
		if _, dup := seenIndices[entry.Index]; dup {
			return fmt.Errorf("proxy_delegates[%d]: duplicate index %d", i, entry.Index)
		}
		seenIndices[entry.Index] = struct{}{}
		if len(entry.Address) != DelegateAddressLen {
			return fmt.Errorf("proxy_delegates[%d].address is %d bytes, expected %d", i, len(entry.Address), DelegateAddressLen)
		}
		if err := ValidateDelegateHandle(entry.Handle); err != nil {
			return fmt.Errorf("proxy_delegates[%d]: %w", i, err)
		}
		if err := ValidateDelegateProofID(entry.ProofId); err != nil {
			return fmt.Errorf("proxy_delegates[%d]: %w", i, err)
		}
		switch entry.Status {
		case DelegateStatusActive, DelegateStatusSuspended:
			if _, dup := liveAddresses[string(entry.Address)]; dup {
				return fmt.Errorf("proxy_delegates[%d]: a second live entry for address %x", i, entry.Address)
			}
			liveAddresses[string(entry.Address)] = struct{}{}
			if _, dup := liveHandles[entry.Handle]; dup {
				return fmt.Errorf("proxy_delegates[%d]: a second live entry for handle %q", i, entry.Handle)
			}
			liveHandles[entry.Handle] = struct{}{}
		case DelegateStatusRetired:
		default:
			return fmt.Errorf("proxy_delegates[%d].status is %d, expected 0, 1 or 2", i, entry.Status)
		}
	}
	return nil
}
