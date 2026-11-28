package keeper

import (
	"context"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// ProxyDelegationBatch handles MsgProxyDelegationBatch, tag 0x09
// (docs/proxy-delegation/contracts-v1.md §5.2). Batches are not accepted
// yet, so it is ErrProxyDelegationDisabled whatever the gate.
func (ms msgServer) ProxyDelegationBatch(context.Context, *types.MsgProxyDelegationBatch) (*types.MsgProxyDelegationBatchResponse, error) {
	return nil, types.ErrProxyDelegationDisabled
}

// SubmitDelegateBallot handles MsgSubmitDelegateBallot (contracts-v1 §5.3).
// A closed gate is ErrProxyDelegationDisabled, and delegate ballots are not
// accepted yet.
func (ms msgServer) SubmitDelegateBallot(goCtx context.Context, msg *types.MsgSubmitDelegateBallot) (*types.MsgSubmitDelegateBallotResponse, error) {
	if err := ms.k.ValidateSubmitDelegateBallot(goCtx, msg); err != nil {
		return nil, err
	}
	return nil, errDelegateBallotsNotAccepted()
}

// RetireDelegate handles MsgRetireDelegate (contracts-v1 §5.3). A closed gate
// is ErrProxyDelegationDisabled. Otherwise it re-runs the retire checks,
// retires the signer's live entry and returns its index.
func (ms msgServer) RetireDelegate(goCtx context.Context, msg *types.MsgRetireDelegate) (*types.MsgRetireDelegateResponse, error) {
	if !types.ProxyDelegationEnabled {
		return nil, types.ErrProxyDelegationDisabled
	}
	delegateIndex, err := ms.k.retireDelegate(sdk.UnwrapSDKContext(goCtx), msg)
	if err != nil {
		return nil, err
	}
	return &types.MsgRetireDelegateResponse{DelegateIndex: delegateIndex}, nil
}
