package app_test

import (
	"crypto/rand"
	"testing"
	"time"

	abci "github.com/cometbft/cometbft/abci/types"
	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"

	svoteapp "github.com/valargroup/vote-sdk/app"
	"github.com/valargroup/vote-sdk/crypto/p521"
	"github.com/valargroup/vote-sdk/testutil"
	votetypes "github.com/valargroup/vote-sdk/x/vote/types"
)

// TestV180UpgradeActivatesSuite1 drives the cutover through ABCI: a
// validator registers a P-521 key with a signed tx, the v1.8.0 upgrade sets
// the activation height, and afterwards a suite 0 creation fails while a
// suite 1 creation snapshots the P-521 key.
func TestV180UpgradeActivatesSuite1(t *testing.T) {
	ta := testutil.SetupTestAppWithChainID(t, "svote-1")
	voteManager := ta.ValidatorAccAddr()
	ta.SeedVoteManagers(voteManager)

	sk, err := p521.RandomScalar(rand.Reader)
	require.NoError(t, err)
	pk, err := new(p521.Point).ScalarBaseMult(sk).Bytes()
	require.NoError(t, err)
	result := ta.DeliverVoteTx(ta.MustBuildSignedCeremonyTx(&votetypes.MsgRegisterP521Key{Creator: voteManager, P521Pk: pk}))
	require.Equal(t, uint32(0), result.Code, result.Log)

	dueHeight := ta.Height + 2
	result = ta.DeliverVoteTx(ta.MustBuildSignedCoordinatorActionTx(voteManager, &votetypes.MsgScheduleUpgrade{
		Creator: voteManager, Name: svoteapp.V180UpgradeName, Height: dueHeight,
	}))
	require.Equal(t, uint32(0), result.Code, result.Log)
	ta.Height++
	ta.Time = ta.Time.Add(5 * time.Second)
	_, err = ta.FinalizeBlock(&abci.RequestFinalizeBlock{Height: ta.Height, Time: ta.Time, ProposerAddress: ta.ProposerAddress})
	require.NoError(t, err)
	_, err = ta.Commit()
	require.NoError(t, err)

	ctx := ta.NewUncachedContext(false, cmtproto.Header{Height: ta.Height})
	activation, err := ta.VoteKeeper().GetSuite1ActivationHeight(ta.VoteKeeper().OpenKVStore(ctx))
	require.NoError(t, err)
	require.EqualValues(t, dueHeight, activation)

	create := testutil.ValidCreateVotingSessionAt(ta.Time)
	create.Creator = voteManager
	result = ta.DeliverVoteTx(ta.MustBuildSignedCoordinatorActionTx(voteManager, create))
	require.NotEqual(t, uint32(0), result.Code, "suite 0 creation after activation must fail")
	require.Contains(t, result.Log, "crypto suite")

	create.CryptoSuite = votetypes.CryptoSuiteP521
	result = ta.DeliverVoteTx(ta.MustBuildSignedCoordinatorActionTx(voteManager, create))
	require.Equal(t, uint32(0), result.Code, result.Log)

	ctx = ta.NewUncachedContext(false, cmtproto.Header{Height: ta.Height})
	round, err := ta.VoteKeeper().FindFirstPendingRound(ta.VoteKeeper().OpenKVStore(ctx), votetypes.CeremonyStatus_CEREMONY_STATUS_REGISTERING)
	require.NoError(t, err)
	require.NotNil(t, round)
	require.Equal(t, votetypes.CryptoSuiteP521, round.CryptoSuite)
	require.Equal(t, pk, round.CeremonyValidators[0].P521Pk)
}
