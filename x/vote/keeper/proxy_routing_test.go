package keeper_test

import (
	"bytes"
	"fmt"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"cosmossdk.io/core/store"
	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/crypto/elgamal"
	svtest "github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/keeper"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// These tests cover how RouteProxyPools, which EndBlock runs once the gate
// is open, skips and refuses rounds (docs/proxy-delegation/contracts-v1.md
// §5.6). x/vote's EndBlock routing tests check the routed buckets.

// routingRoundID is the round of the routing tests.
var routingRoundID = bytes.Repeat([]byte{0xE1}, 32)

// routingFixture is an ACTIVE proxy round in a fresh store.
type routingFixture struct {
	t      *testing.T
	ctx    sdk.Context
	keeper *keeper.Keeper
	eaPK   *elgamal.PublicKey
	round  *types.VoteRound
	shares int
}

// newDefaultRoutingFixture stores an ACTIVE proxy round routingRoundID
// with proposals of 2, 3 and 4 options.
func newDefaultRoutingFixture(t *testing.T) *routingFixture {
	t.Helper()
	_, eaPK := proxytest.ElectionKey("routing/ea_sk")
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	round := proxytest.Round(routingRoundID, 2, 3, 4)
	round.VoteEndTime = proxyTestTime + 10*proxyTestDay
	round.EaPk = eaPK.Point.ToAffineCompressed()
	f := &routingFixture{
		t:      t,
		ctx:    testCtx.Ctx,
		keeper: keeper.NewKeeper(runtime.NewKVStoreService(key), svtest.TestAuthority, log.NewNopLogger(), nil, nil),
		eaPK:   eaPK,
		round:  round,
	}
	require.NoError(t, f.keeper.SetVoteRound(f.kv(), f.round))
	return f
}

// kv opens the fixture's vote store.
func (f *routingFixture) kv() store.KVStore {
	return f.keeper.OpenKVStore(f.ctx)
}

// addTally adds an encryption of v, under fresh counter-derived randomness,
// to the tally at (proposalID, decision) as a reveal does.
func (f *routingFixture) addTally(proposalID, decision uint32, v uint64) {
	f.t.Helper()
	f.shares++
	ct, err := elgamal.EncryptWithRandomness(f.eaPK, v, proxytest.Scalar(fmt.Sprintf("share/%d", f.shares)))
	require.NoError(f.t, err)
	bz, err := elgamal.MarshalCiphertext(ct)
	require.NoError(f.t, err)
	require.NoError(f.t, f.keeper.AddToTally(f.kv(), f.round.VoteRoundId, proposalID, decision, bz))
}

// seed reveals a direct share of 3 for option 0 of proposal 1 and a pool
// share of 10 for delegate 1, and stores delegate 1's ballot.
func (f *routingFixture) seed() {
	f.t.Helper()
	f.addTally(1, 0, 3)
	f.addTally(types.PoolProposalID, 1, 10)
	require.NoError(f.t, f.keeper.SetDelegateBallot(f.kv(), &types.DelegateBallotRecord{
		VoteRoundId:   f.round.VoteRoundId,
		DelegateIndex: 1,
		Options:       []uint32{0, 1, 2},
		Height:        100,
	}))
}

// route runs RouteProxyPools on the fixture's round under a fresh event
// manager and, on success, stores the round, as EndBlock does next.
func (f *routingFixture) route() error {
	f.ctx = f.ctx.WithEventManager(sdk.NewEventManager())
	if err := f.keeper.RouteProxyPools(f.ctx, f.round); err != nil {
		return err
	}
	return f.keeper.SetVoteRound(f.kv(), f.round)
}

// tallies returns every tally and share count of the round, pools included,
// by raw key.
func (f *routingFixture) tallies() map[string][]byte {
	f.t.Helper()
	roundID := f.round.VoteRoundId
	return proxytest.Values(f.t, f.kv(), append(slices.Clone(types.TallyPrefix), roundID...), append(slices.Clone(types.ShareCountPrefix), roundID...))
}

// tallyKey returns the round's TallyKey(p, o).
func (f *routingFixture) tallyKey(p, o uint32) []byte {
	f.t.Helper()
	key, err := types.TallyKey(f.round.VoteRoundId, p, o)
	require.NoError(f.t, err)
	return key
}

// TestRouteProxyPoolsRunsOnce checks that pools_routed makes routing run
// once: routing again, with the same round or the one read back from the
// store, changes nothing and emits nothing.
func TestRouteProxyPoolsRunsOnce(t *testing.T) {
	f := newDefaultRoutingFixture(t)
	f.seed()
	before := f.tallies()
	require.NoError(t, f.route())
	routed := f.tallies()
	require.NotEqual(t, before, routed)
	stored, err := f.keeper.GetVoteRound(f.kv(), routingRoundID)
	require.NoError(t, err)
	require.True(t, stored.ProxyDelegation.PoolsRouted)

	for _, round := range []*types.VoteRound{f.round, stored} {
		ctx := f.ctx.WithEventManager(sdk.NewEventManager())
		require.NoError(t, f.keeper.RouteProxyPools(ctx, round))
		require.Equal(t, routed, f.tallies())
		require.Empty(t, ctx.EventManager().Events())
	}
}

// TestRouteProxyPoolsSkipsRoundsWithoutTheFlag checks that a round without
// field 31, or with it unset, is left alone even with pools and ballots
// stored under it: no tally changes, the round is not marked and no event
// is emitted.
func TestRouteProxyPoolsSkipsRoundsWithoutTheFlag(t *testing.T) {
	for name, state := range map[string]*types.ProxyDelegationRoundState{
		"without field 31": nil,
		"not enabled":      {},
	} {
		t.Run(name, func(t *testing.T) {
			f := newDefaultRoutingFixture(t)
			f.round.ProxyDelegation = state
			f.seed()
			before := f.tallies()
			require.NoError(t, f.route())
			require.Equal(t, before, f.tallies())
			require.False(t, f.round.GetProxyDelegation().GetPoolsRouted())
			require.Empty(t, f.ctx.EventManager().Events())
		})
	}
}

// TestRouteProxyPoolsHaltsOnCorruptState checks that routing refuses state
// the chain never writes with ErrRoutingCorruptState, which EndBlock returns
// to halt the chain, before writing anything: no tally changes, the round is
// not marked and no event is emitted.
func TestRouteProxyPoolsHaltsOnCorruptState(t *testing.T) {
	// set writes value at key, failing the test on a store error.
	set := func(f *routingFixture, key, value []byte) {
		require.NoError(f.t, f.kv().Set(key, value))
	}
	notAPoint := bytes.Repeat([]byte{0xff}, elgamal.CiphertextSize)
	for _, tc := range []struct {
		name    string
		corrupt func(f *routingFixture)
	}{
		{"a ballot that does not decode", func(f *routingFixture) {
			key, err := types.DelegateBallotKey(f.round.VoteRoundId, 1)
			require.NoError(f.t, err)
			set(f, key, []byte{0xff})
		}},
		{"a pool that does not decode", func(f *routingFixture) { set(f, f.tallyKey(types.PoolProposalID, 1), notAPoint) }},
		{"a missing ea_pk", func(f *routingFixture) { f.round.EaPk = nil }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newDefaultRoutingFixture(t)
			f.seed()
			tc.corrupt(f)
			before := f.tallies()
			require.ErrorIs(t, f.route(), keeper.ErrRoutingCorruptState)
			require.Equal(t, before, f.tallies())
			require.False(t, f.round.ProxyDelegation.PoolsRouted)
			require.Empty(t, f.ctx.EventManager().Events())
		})
	}
}
