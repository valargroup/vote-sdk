package keeper_test

import (
	"bytes"
	"testing"
	"time"

	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"
	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/internal/earlyclose"
	svtest "github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/keeper"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

func TestRegtestEarlyCloseBoundary(t *testing.T) {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	ctx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test")).Ctx.WithChainID(earlyclose.Chain)
	k := keeper.NewKeeper(runtime.NewKVStoreService(key), svtest.TestAuthority, log.NewNopLogger(), nil, nil)
	store := k.OpenKVStore(ctx)
	id, other := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
	const activation = 1798728928
	const original = 1798814412
	for _, round := range [][]byte{id, other} {
		require.NoError(t, k.SetVoteRound(store, &types.VoteRound{VoteRoundId: round, VoteEndTime: original, Status: types.SessionStatus_SESSION_STATUS_ACTIVE}))
	}
	require.NoError(t, earlyclose.Activate(store, id, activation, original))
	require.NoError(t, earlyclose.Activate(store, id, activation+300, original))
	cutoff := time.Unix(activation+600, 0)
	require.NoError(t, k.ValidateRoundForVoting(ctx.WithBlockTime(cutoff.Add(-time.Nanosecond)), id))
	for _, at := range []time.Time{cutoff, cutoff.Add(time.Second)} {
		// Even before EndBlock marks the round tallying, admission must stop.
		require.ErrorIs(t, k.ValidateRoundForVoting(ctx.WithBlockTime(at), id), types.ErrRoundNotActive)
		require.NoError(t, k.ValidateRoundForVoting(ctx.WithBlockTime(at), other))
		require.NoError(t, k.ValidateRoundForVoting(ctx.WithBlockTime(at).WithChainID("different"), id))
	}
	saved, err := k.GetVoteRound(store, id)
	require.NoError(t, err)
	require.Equal(t, uint64(original), saved.VoteEndTime)
}
