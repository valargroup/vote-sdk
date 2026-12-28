//go:build halo2

package app_test

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"

	voteapi "github.com/valargroup/vote-sdk/api"
	"github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

type bonsaiDelegation struct {
	msg      *types.MsgDelegateBonsai
	listRoot []byte
}

func readBonsaiDelegation(t *testing.T, name string) bonsaiDelegation {
	t.Helper()
	raw, err := os.ReadFile(filepath.Join("..", "ffi", "zkp", "testdata", name+".bin"))
	require.NoError(t, err)
	msg := &types.MsgDelegateBonsai{
		VoteRoundId: raw[0:32], BonsaiNullifier: raw[64:96], VanCmx: raw[96:128], Proof: raw[160:],
	}
	require.Equal(t, raw[128:160], types.ComputeBonsaiDelegationTag(msg), "message tag differs from the prover's")
	return bonsaiDelegation{msg: msg, listRoot: raw[32:64]}
}

func seedBonsaiRound(app *testutil.TestApp, t *testing.T, roundID, listRoot []byte, listSize uint64) {
	t.Helper()
	ctx := app.NewUncachedContext(false, cmtproto.Header{Height: app.Height, Time: app.Time})
	session := testutil.ValidCreateVotingSessionAt(app.Time.Add(time.Hour))
	require.NoError(t, app.VoteKeeper().SetVoteRound(app.VoteKeeper().OpenKVStore(ctx), &types.VoteRound{
		VoteRoundId: roundID, SnapshotHeight: session.SnapshotHeight, SnapshotBlockhash: session.SnapshotBlockhash,
		ProposalsHash: session.ProposalsHash, VoteEndTime: session.VoteEndTime, NullifierImtRoot: session.NullifierImtRoot,
		NcRoot: session.NcRoot, Creator: session.Creator, Proposals: session.Proposals, EaPk: make([]byte, 32),
		Status: types.SessionStatus_SESSION_STATUS_ACTIVE, AddressListRoot: listRoot, AddressListSize: listSize,
	}))
	app.NextBlock()
}

func bonsaiLeaves(t *testing.T, app *testutil.TestApp, roundID []byte) uint64 {
	t.Helper()
	ctx := app.NewUncachedContext(false, cmtproto.Header{Height: app.Height, Time: app.Time})
	tree, err := app.VoteKeeper().GetCommitmentTreeState(app.VoteKeeper().OpenKVStore(ctx), roundID)
	require.NoError(t, err)
	return tree.NextIndex
}

func requireRefused(t *testing.T, app *testutil.TestApp, msg types.VoteMessage, reason string) {
	t.Helper()
	tx := testutil.MustEncodeVoteTx(msg)
	check := app.CheckTxSync(tx)
	require.NotZero(t, check.Code, "the mempool took it")
	require.Contains(t, check.Log, reason)
	result := app.DeliverVoteTx(tx)
	require.NotZero(t, result.Code, "a block took it")
	require.Contains(t, result.Log, reason)
}

func TestBonsaiDelegation(t *testing.T) {
	alice, again, bob := readBonsaiDelegation(t, "bonsai_alice"), readBonsaiDelegation(t, "bonsai_alice_again"), readBonsaiDelegation(t, "bonsai_bob")
	round := alice.msg.VoteRoundId
	require.Equal(t, alice.msg.BonsaiNullifier, again.msg.BonsaiNullifier)
	require.NotEqual(t, alice.msg.VanCmx, again.msg.VanCmx)
	require.NotEqual(t, alice.msg.BonsaiNullifier, bob.msg.BonsaiNullifier)

	app := testutil.SetupTestApp(t)
	seedBonsaiRound(app, t, round, alice.listRoot, 2)

	copyOf := func(change func(*types.MsgDelegateBonsai)) *types.MsgDelegateBonsai {
		msg := &types.MsgDelegateBonsai{
			VoteRoundId: bytes.Clone(alice.msg.VoteRoundId), BonsaiNullifier: bytes.Clone(alice.msg.BonsaiNullifier),
			VanCmx: bytes.Clone(alice.msg.VanCmx), Proof: bytes.Clone(alice.msg.Proof),
		}
		change(msg)
		return msg
	}
	requireRefused(t, app, copyOf(func(m *types.MsgDelegateBonsai) { m.VanCmx = again.msg.VanCmx }), "bonsai delegation")
	requireRefused(t, app, copyOf(func(m *types.MsgDelegateBonsai) { m.BonsaiNullifier = bob.msg.BonsaiNullifier }), "bonsai delegation")
	requireRefused(t, app, copyOf(func(m *types.MsgDelegateBonsai) { m.Proof[len(m.Proof)/2] ^= 1 }), "bonsai delegation")
	requireRefused(t, app, copyOf(func(m *types.MsgDelegateBonsai) { m.Proof = append(m.Proof, 0) }), "bonsai delegation")
	require.Zero(t, bonsaiLeaves(t, app, round))

	tx := testutil.MustEncodeVoteTx(alice.msg)
	require.Zero(t, app.CheckTxSync(tx).Code)
	results := app.DeliverVoteTxs([][]byte{tx, testutil.MustEncodeVoteTx(again.msg)})
	require.Zero(t, results[0].Code, results[0].Log)
	require.NotZero(t, results[1].Code, "a second delegation in the same block")
	require.Contains(t, results[1].Log, "nullifier")
	require.EqualValues(t, 1, bonsaiLeaves(t, app, round))

	requireRefused(t, app, alice.msg, "nullifier")
	requireRefused(t, app, again.msg, "nullifier")

	result := app.DeliverVoteTx(testutil.MustEncodeVoteTx(bob.msg))
	require.Zero(t, result.Code, result.Log)
	require.EqualValues(t, 2, bonsaiLeaves(t, app, round))
}

func TestBonsaiDelegationNeedsItsOwnRound(t *testing.T) {
	alice := readBonsaiDelegation(t, "bonsai_alice")
	ironwood, otherRound, otherList := testutil.FpLE(1), testutil.FpLE(2), testutil.FpLE(3)
	app := testutil.SetupTestApp(t)
	seedBonsaiRound(app, t, ironwood, nil, 0)
	seedBonsaiRound(app, t, otherRound, alice.listRoot, 2)
	seedBonsaiRound(app, t, alice.msg.VoteRoundId, otherList, 2)

	moved := func(round []byte) *types.MsgDelegateBonsai {
		return &types.MsgDelegateBonsai{
			VoteRoundId: round, BonsaiNullifier: alice.msg.BonsaiNullifier, VanCmx: alice.msg.VanCmx, Proof: alice.msg.Proof,
		}
	}
	requireRefused(t, app, moved(ironwood), types.ErrWrongDelegationKind.Error())
	requireRefused(t, app, moved(otherRound), "bonsai delegation")
	requireRefused(t, app, alice.msg, "bonsai delegation")
	requireRefused(t, app, testutil.ValidDelegation(otherRound, 0x10), types.ErrWrongDelegationKind.Error())
}

func TestBonsaiDelegationHasOneEncoding(t *testing.T) {
	alice := readBonsaiDelegation(t, "bonsai_alice")
	app := testutil.SetupTestApp(t)
	seedBonsaiRound(app, t, alice.msg.VoteRoundId, alice.listRoot, 2)
	tx := testutil.MustEncodeVoteTx(alice.msg)
	require.Equal(t, voteapi.TagDelegateBonsai, tx[0])
	padded := append(bytes.Clone(tx), 0x78, 0x01)
	require.NotZero(t, app.DeliverVoteTx(padded).Code)
	require.Zero(t, app.DeliverVoteTx(tx).Code)
}
