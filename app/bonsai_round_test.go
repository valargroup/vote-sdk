package app_test

import (
	"bytes"
	"crypto/rand"
	"testing"

	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/crypto/elgamal"
	"github.com/valargroup/vote-sdk/ffi/roundid"
	"github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

func bonsaiRoundApp(t *testing.T, chainID string) *testutil.TestApp {
	t.Helper()
	app := testutil.SetupTestAppWithChainID(t, chainID)
	app.SeedVoteManagers(app.ValidatorAccAddr())
	for seed := byte(0xD1); seed <= 0xD3; seed++ {
		_, pk := elgamal.KeyGen(rand.Reader)
		addr := sdk.ValAddress(bytes.Repeat([]byte{seed}, 20)).String()
		seedBondedValidatorWithPallasKey(t, app, addr, pk.Point.ToAffineCompressed())
	}
	app.NextBlock()
	return app
}

func TestRoundStoresAddressListAndCommitsToIt(t *testing.T) {
	list := bytes.Repeat([]byte{0x03}, 32)
	ids := map[string][]byte{}
	for _, chainID := range []string{"svote-bonsai-1", "svote-bonsai-2"} {
		app := bonsaiRoundApp(t, chainID)
		msg := testutil.ValidCreateVotingSessionAt(app.Time)
		msg.Creator = app.ValidatorAccAddr()
		msg.AddressListRoot = list
		msg.AddressListSize = 3

		height := uint64(app.Height + 1)
		want, err := roundid.ForSession(chainID, height, msg)
		require.NoError(t, err)
		result := app.DeliverVoteTx(app.MustBuildSignedCoordinatorActionTx(msg.Creator, msg))
		require.Zero(t, result.Code, result.Log)

		round := app.MustGetVoteRound(want[:])
		require.Equal(t, list, round.AddressListRoot)
		require.EqualValues(t, 3, round.AddressListSize)
		require.Equal(t, height, round.CreatedAtHeight)
		require.NotEqual(t, deriveRoundIDForCreateHeight(t, msg, height), want[:])
		ids[chainID] = want[:]
	}
	require.NotEqual(t, ids["svote-bonsai-1"], ids["svote-bonsai-2"])
}

func TestRoundRefusesBadAddressList(t *testing.T) {
	app := bonsaiRoundApp(t, "svote-bonsai-1")
	for name, list := range map[string][]byte{
		"short":         {1, 2, 3},
		"not canonical": bytes.Repeat([]byte{0xFF}, 32),
	} {
		msg := testutil.ValidCreateVotingSessionAt(app.Time)
		msg.Creator = app.ValidatorAccAddr()
		msg.AddressListRoot = list
		msg.AddressListSize = 3
		result := app.DeliverVoteTx(app.MustBuildSignedCoordinatorActionTx(msg.Creator, msg))
		require.NotZero(t, result.Code, name)
		require.Contains(t, result.Log, "address_list_root", name)
	}
}

func TestBonsaiRoundRefusesIronwoodDelegations(t *testing.T) {
	app := testutil.SetupTestApp(t)
	session := testutil.ValidCreateVotingSessionAt(app.Time)
	session.AddressListRoot = testutil.FpLE(3)
	session.AddressListSize = 2
	round := app.SeedVotingSession(session)

	delegation := testutil.ValidDelegation(round, 0x10)
	for name, msg := range map[string]types.VoteMessage{
		"delegate": delegation,
		"delegate and vote": &types.MsgDelegateAndCastVoteBatch{
			Delegation: delegation,
			Batch:      &types.MsgCastVoteBatch{Votes: testutil.ValidCastVoteN(round, 0, 1, 0x70)},
		},
	} {
		tx := testutil.MustEncodeVoteTx(msg)
		require.Contains(t, app.CheckTxSync(tx).Log, types.ErrWrongDelegationKind.Error(), name)
		require.Contains(t, app.DeliverVoteTx(tx).Log, types.ErrWrongDelegationKind.Error(), name)
	}
}
