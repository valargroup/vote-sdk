package app_test

import (
	"encoding/hex"
	"testing"
	"time"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/internal/saplingclose"
	"github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

func TestSaplingEarlyClose(t *testing.T) {
	id, err := hex.DecodeString("58b1da994f3d3cf5f45db33e289aac9692191340408eddb15c6dc6710275c104")
	require.NoError(t, err)
	other := make([]byte, 32)
	cutoff := time.Date(2027, 1, 4, 18, 0, 0, 0, time.UTC)
	original := uint64(cutoff.Add(24 * time.Hour).Unix())
	for _, tt := range []struct {
		name, chain  string
		apply, early bool
	}{
		{"applied on production", "zvote-1", true, true},
		{"binary alone", "zvote-1", false, false},
		{"same plan on staging", "svote-1", true, false},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ta := testutil.SetupTestAppWithChainID(t, tt.chain)
			manager := ta.ValidatorAccAddr()
			ta.SeedVoteManagers(manager)
			ctx := ta.NewUncachedContext(false, cmtproto.Header{Height: ta.Height})
			store := ta.VoteKeeper().OpenKVStore(ctx)
			for _, rid := range [][]byte{id, other} {
				require.NoError(t, ta.VoteKeeper().SetVoteRound(store, &types.VoteRound{
					VoteRoundId: rid, VoteEndTime: original, Status: types.SessionStatus_SESSION_STATUS_ACTIVE,
				}))
			}
			ta.NextBlock()
			if tt.apply {
				tx := ta.MustBuildSignedCoordinatorActionTx(manager, &types.MsgScheduleUpgrade{
					Creator: manager, Name: saplingclose.Plan, Height: ta.Height + 2, Info: "{}",
				})
				res := ta.DeliverVoteTx(tx)
				require.Zero(t, res.Code, res.Log)
				ta.NextBlock()
				ta.RestartBeforeNextBlock()
			}
			ta.NextBlockAtTime(cutoff.Add(-time.Second))
			ctx = ta.NewUncachedContext(false, cmtproto.Header{ChainID: tt.chain, Height: ta.Height, Time: cutoff})
			k := ta.VoteKeeper()
			require.NoError(t, k.ValidateRoundForVoting(ctx.WithBlockTime(cutoff.Add(-time.Nanosecond)), id))
			require.NoError(t, k.ValidateRoundForVoting(ctx, other))
			err := k.ValidateRoundForVoting(ctx, id)
			if tt.early {
				require.ErrorIs(t, err, types.ErrRoundNotActive)
			} else {
				require.NoError(t, err)
			}
			ta.NextBlockAtTime(cutoff)
			store = k.OpenKVStore(ta.NewUncachedContext(false, cmtproto.Header{Height: ta.Height}))
			for _, rid := range [][]byte{id, other} {
				round, err := k.GetVoteRound(store, rid)
				require.NoError(t, err)
				require.Equal(t, original, round.VoteEndTime)
				require.Equal(t, rid, round.VoteRoundId)
				if tt.early && hex.EncodeToString(rid) == saplingclose.Round {
					require.Equal(t, types.SessionStatus_SESSION_STATUS_TALLYING, round.Status)
					require.Equal(t, uint64(cutoff.Unix()), round.TallyPhaseStart)
				} else {
					require.Equal(t, types.SessionStatus_SESSION_STATUS_ACTIVE, round.Status)
				}
			}
		})
	}
}
