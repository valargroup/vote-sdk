package keeper

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"slices"
	"strconv"
	"strings"

	"cosmossdk.io/core/store"
	errorsmod "cosmossdk.io/errors"
	sdk "github.com/cosmos/cosmos-sdk/types"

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

// signerLiveDelegate returns the live entry of the account that signed a
// delegate ballot, found through its address record, or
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
// that passed ValidateBasic (docs/proxy-delegation/contracts-v1.md §5.3), in
// that section's order, without writing state. The ante runs it, and the
// handler runs it again. Each failure carries its registered code (§6).
func (k *Keeper) ValidateSubmitDelegateBallot(ctx context.Context, msg *types.MsgSubmitDelegateBallot) error {
	_, err := k.checkSubmitDelegateBallot(sdk.UnwrapSDKContext(ctx), k.OpenKVStore(ctx), msg)
	return err
}

// checkSubmitDelegateBallot runs ValidateSubmitDelegateBallot's checks and
// returns the signer's live entry. CheckTx and RecheckTx skip the
// vote_end_time check while the header time is unset after a restart, as
// ValidateRoundForVoting does; FinalizeBlock always applies it.
func (k *Keeper) checkSubmitDelegateBallot(ctx sdk.Context, kvStore store.KVStore, msg *types.MsgSubmitDelegateBallot) (*types.ProxyDelegateEntry, error) {
	if !types.ProxyDelegationEnabled {
		return nil, types.ErrProxyDelegationDisabled
	}
	roundID := msg.GetVoteRoundId()
	round, err := k.GetVoteRound(kvStore, roundID)
	if errors.Is(err, types.ErrRoundNotFound) {
		return nil, errorsmod.Wrapf(types.ErrRoundNotFound, "round %x", roundID)
	}
	if err != nil {
		return nil, err
	}
	entry, err := k.signerLiveDelegate(kvStore, msg.GetCreator())
	if err != nil {
		return nil, err
	}
	// Nothing that can change while the entry stays live comes before this
	// check, so a retry of a landed ballot is ErrDelegateBallotExists.
	stored, err := k.HasDelegateBallot(kvStore, roundID, entry.Index)
	if err != nil {
		return nil, err
	}
	if stored {
		return nil, errorsmod.Wrapf(types.ErrDelegateBallotExists, "delegate %d has a ballot in round %x", entry.Index, roundID)
	}

	if round.Status != types.SessionStatus_SESSION_STATUS_ACTIVE {
		return nil, errorsmod.Wrapf(types.ErrRoundNotActive, "round %x is %s", roundID, round.Status)
	}
	switch blockTime := ctx.BlockTime().Unix(); {
	case blockTime < 0 && (ctx.IsCheckTx() || ctx.IsReCheckTx()):
		// The header time is unset; FinalizeBlock checks the end time.
	case blockTime < 0:
		return nil, errorsmod.Wrapf(types.ErrRoundNotActive, "invalid block time %d", blockTime)
	case uint64(blockTime) >= round.VoteEndTime:
		return nil, errorsmod.Wrapf(types.ErrRoundNotActive, "vote_end_time %d <= block_time %d", round.VoteEndTime, blockTime)
	}
	if !round.GetProxyDelegation().GetEnabled() {
		return nil, errorsmod.Wrapf(types.ErrProxyDelegationDisabled, "round %x is not a proxy round", roundID)
	}

	if entry.Status == types.DelegateStatusSuspended {
		return nil, errorsmod.Wrapf(types.ErrDelegateSuspended, "delegate %d, reason %d", entry.Index, entry.StatusReason)
	}
	if err := types.ValidateDelegateBallotOptions(round, msg.GetOptions()); err != nil {
		return nil, err
	}
	return entry, nil
}

// submitDelegateBallot re-runs every ballot check, then stores the ballot at
// 0x1B round d, emits delegate_ballot and returns d (contracts-v1 §5.3).
func (k *Keeper) submitDelegateBallot(ctx sdk.Context, msg *types.MsgSubmitDelegateBallot) (uint32, error) {
	kvStore := k.OpenKVStore(ctx)
	entry, err := k.checkSubmitDelegateBallot(ctx, kvStore, msg)
	if err != nil {
		return 0, err
	}
	if err := k.SetDelegateBallot(kvStore, &types.DelegateBallotRecord{
		VoteRoundId:   bytes.Clone(msg.VoteRoundId),
		DelegateIndex: entry.Index,
		Options:       slices.Clone(msg.Options),
		Height:        uint64(ctx.BlockHeight()),
	}); err != nil {
		return 0, err
	}

	options := make([]string, len(msg.Options))
	for i, option := range msg.Options {
		options[i] = strconv.FormatUint(uint64(option), 10)
	}
	ctx.EventManager().EmitEvent(sdk.NewEvent(
		types.EventTypeDelegateBallot,
		sdk.NewAttribute(types.AttributeKeyRoundID, hex.EncodeToString(msg.VoteRoundId)),
		sdk.NewAttribute(types.AttributeKeyDelegateIndex, strconv.FormatUint(uint64(entry.Index), 10)),
		sdk.NewAttribute(types.AttributeKeyOptions, strings.Join(options, ",")),
	))
	return entry.Index, nil
}
