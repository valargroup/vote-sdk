package keeper

import (
	"context"
	"fmt"

	"cosmossdk.io/core/store"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// ValidateIronwoodDelegation refuses Ironwood delegations in a round with an address list.
func (k *Keeper) ValidateIronwoodDelegation(kvStore store.KVStore, roundID []byte) error {
	round, err := k.GetVoteRound(kvStore, roundID)
	if err != nil {
		return err
	}
	if len(round.AddressListRoot) != 0 {
		return fmt.Errorf("%w: only Bonsai holders can delegate", types.ErrWrongDelegationKind)
	}
	return nil
}

// ValidateBonsaiDelegation refuses Bonsai delegations in a round without an address list.
func (k *Keeper) ValidateBonsaiDelegation(kvStore store.KVStore, roundID []byte) error {
	round, err := k.GetVoteRound(kvStore, roundID)
	if err != nil {
		return err
	}
	if len(round.AddressListRoot) == 0 {
		return fmt.Errorf("%w: the round has no Bonsai address list", types.ErrWrongDelegationKind)
	}
	return nil
}

// DelegateBonsai handles MsgDelegateBonsai: it records the nullifier and appends the
// VAN to the round's commitment tree, where MsgCastVote spends it like any other.
func (ms msgServer) DelegateBonsai(goCtx context.Context, msg *types.MsgDelegateBonsai) (*types.MsgDelegateBonsaiResponse, error) {
	ctx := sdk.UnwrapSDKContext(goCtx)
	kvStore := ms.k.OpenKVStore(ctx)

	if err := ms.k.ValidateBonsaiDelegation(kvStore, msg.VoteRoundId); err != nil {
		return nil, err
	}
	if err := ms.k.CheckAndSetNullifier(kvStore, types.NullifierTypeBonsai, msg.VoteRoundId, msg.BonsaiNullifier); err != nil {
		return nil, err
	}
	index, err := ms.k.AppendCommitment(kvStore, msg.VoteRoundId, msg.VanCmx)
	if err != nil {
		return nil, err
	}

	ctx.EventManager().EmitEvent(sdk.NewEvent(
		types.EventTypeDelegateBonsai,
		sdk.NewAttribute(types.AttributeKeyRoundID, fmt.Sprintf("%x", msg.VoteRoundId)),
		sdk.NewAttribute(types.AttributeKeyLeafIndex, fmt.Sprintf("%d", index)),
	))
	return &types.MsgDelegateBonsaiResponse{}, nil
}
