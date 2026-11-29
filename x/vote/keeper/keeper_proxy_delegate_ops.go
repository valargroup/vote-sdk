package keeper

import (
	"context"

	"cosmossdk.io/core/store"
	errorsmod "cosmossdk.io/errors"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// retireProxyDelegate stores entry as RETIRED with reason and deletes its
// address and handle records, so both can be registered again (contracts-v1
// §3.3, §5.5).
func (k *Keeper) retireProxyDelegate(kvStore store.KVStore, entry *types.ProxyDelegateEntry, reason uint32) error {
	entry.Status, entry.StatusReason = types.DelegateStatusRetired, reason
	if err := k.SetProxyDelegateEntry(kvStore, entry); err != nil {
		return err
	}
	addressKey, err := types.ProxyDelegateAddressKey(entry.Address)
	if err != nil {
		return err
	}
	if err := kvStore.Delete(addressKey); err != nil {
		return err
	}
	return kvStore.Delete(types.ProxyDelegateHandleKey(entry.Handle))
}

// ValidateSubmitDelegateBallot runs the checks of a MsgSubmitDelegateBallot
// that passed ValidateBasic (contracts-v1 §5.3). Delegate ballots are not
// accepted yet (errDelegateBallotsNotAccepted).
func (k *Keeper) ValidateSubmitDelegateBallot(context.Context, *types.MsgSubmitDelegateBallot) error {
	if !types.ProxyDelegationEnabled {
		return types.ErrProxyDelegationDisabled
	}
	return errDelegateBallotsNotAccepted()
}

// errDelegateBallotsNotAccepted refuses a delegate ballot. Ballots are not
// accepted yet, since there are no proxy rounds to ballot in.
func errDelegateBallotsNotAccepted() error {
	return errorsmod.Wrap(types.ErrProxyDelegationDisabled, "delegate ballots are not accepted yet")
}
