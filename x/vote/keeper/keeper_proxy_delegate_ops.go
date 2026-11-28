package keeper

import (
	"context"
	"strconv"

	"cosmossdk.io/core/store"
	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// ValidateRetireDelegate runs the checks of a MsgRetireDelegate that passed
// ValidateBasic (docs/proxy-delegation/contracts-v1.md §5.3) without writing
// state: the dormancy gate, then the signer's live entry, which must not be
// SUSPENDED. The ante runs it, and the handler runs it again. Each failure
// carries its registered code (§6).
func (k *Keeper) ValidateRetireDelegate(ctx context.Context, msg *types.MsgRetireDelegate) error {
	_, err := k.checkRetireDelegate(k.OpenKVStore(ctx), msg)
	return err
}

// checkRetireDelegate runs ValidateRetireDelegate's checks and returns the
// signer's live entry. A suspended entry cannot retire itself, so a
// suspension is not escaped by registering again.
func (k *Keeper) checkRetireDelegate(kvStore store.KVStore, msg *types.MsgRetireDelegate) (*types.ProxyDelegateEntry, error) {
	if !types.ProxyDelegationEnabled {
		return nil, types.ErrProxyDelegationDisabled
	}
	entry, err := k.signerLiveDelegate(kvStore, msg.GetCreator())
	if err != nil {
		return nil, err
	}
	if entry.Status == types.DelegateStatusSuspended {
		return nil, errorsmod.Wrapf(types.ErrDelegateSuspended, "delegate %d, reason %d, cannot retire itself", entry.Index, entry.StatusReason)
	}
	return entry, nil
}

// retireDelegate re-runs the retire checks, then retires the signer's live
// entry with reason 0, emits delegate_retired and returns the entry's index
// (contracts-v1 §5.3).
func (k *Keeper) retireDelegate(ctx sdk.Context, msg *types.MsgRetireDelegate) (uint32, error) {
	kvStore := k.OpenKVStore(ctx)
	entry, err := k.checkRetireDelegate(kvStore, msg)
	if err != nil {
		return 0, err
	}
	if err := k.retireProxyDelegate(kvStore, entry, 0); err != nil {
		return 0, err
	}
	address, err := types.FormatDelegateAddress(entry.Address)
	if err != nil {
		return 0, err
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent(
		types.EventTypeDelegateRetired,
		sdk.NewAttribute(types.AttributeKeyDelegateIndex, strconv.FormatUint(uint64(entry.Index), 10)),
		sdk.NewAttribute(types.AttributeKeyAddress, address),
	))
	return entry.Index, nil
}

// retireProxyDelegate stores entry as RETIRED with reason and deletes its
// address and handle records, so both can be registered again (contracts-v1
// §3.3, §5.3).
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

// signerLiveDelegate returns the live entry of the account that signed a
// delegate message, found through its address record, or
// ErrDelegateNotFound when the account has none.
func (k *Keeper) signerLiveDelegate(kvStore store.KVStore, creator string) (*types.ProxyDelegateEntry, error) {
	address, err := sdk.AccAddressFromBech32(creator)
	if err != nil {
		return nil, errorsmod.Wrapf(types.ErrInvalidField, "creator %q is not a valid bech32 address: %v", creator, err)
	}
	if len(address) != types.DelegateAddressLen {
		return nil, errorsmod.Wrapf(types.ErrDelegateNotFound, "%s has no live delegate entry", creator)
	}
	d, found, err := k.GetProxyDelegateByAddress(kvStore, address)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, errorsmod.Wrapf(types.ErrDelegateNotFound, "%s has no live delegate entry", creator)
	}
	return k.GetProxyDelegateEntry(kvStore, d)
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
