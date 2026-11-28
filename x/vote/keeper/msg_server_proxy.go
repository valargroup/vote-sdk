package keeper

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// ProxyDelegationBatch handles MsgProxyDelegationBatch, tag 0x09
// (docs/proxy-delegation/contracts-v1.md §5.2). A closed gate is
// ErrProxyDelegationDisabled; otherwise it applies the batch with
// executeProxyDelegationBatch.
func (ms msgServer) ProxyDelegationBatch(goCtx context.Context, msg *types.MsgProxyDelegationBatch) (*types.MsgProxyDelegationBatchResponse, error) {
	if !types.ProxyDelegationEnabled {
		return nil, types.ErrProxyDelegationDisabled
	}
	return ms.k.executeProxyDelegationBatch(sdk.UnwrapSDKContext(goCtx), msg)
}

// SubmitDelegateBallot handles MsgSubmitDelegateBallot (contracts-v1 §5.3).
// A closed gate is ErrProxyDelegationDisabled. Otherwise it re-runs every
// ballot check, stores the ballot and returns the signer's delegate index.
func (ms msgServer) SubmitDelegateBallot(goCtx context.Context, msg *types.MsgSubmitDelegateBallot) (*types.MsgSubmitDelegateBallotResponse, error) {
	if !types.ProxyDelegationEnabled {
		return nil, types.ErrProxyDelegationDisabled
	}
	delegateIndex, err := ms.k.submitDelegateBallot(sdk.UnwrapSDKContext(goCtx), msg)
	if err != nil {
		return nil, err
	}
	return &types.MsgSubmitDelegateBallotResponse{DelegateIndex: delegateIndex}, nil
}
