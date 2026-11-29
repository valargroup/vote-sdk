package keeper

import (
	"bytes"
	"slices"
	"testing"

	"github.com/mikelodder7/curvey"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/crypto/elgamal"
	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// These tests force a degenerate routing re-randomizer
// (docs/proxy-delegation/contracts-v1.md §5.6), which a real hash reaches
// with probability about 2^-250.

// routingDegenerateFixture is a valid bucket and two buckets whose C1 or C2
// the randomness s cancels.
type routingDegenerateFixture struct {
	eaPK      *elgamal.PublicKey
	roundID   []byte
	s         curvey.Scalar
	plain     *elgamal.Ciphertext // Enc(15, 99)
	cancelsC1 *elgamal.Ciphertext // C1 = -s*G, so adding Enc(0, s) makes C1 the identity
	cancelsC2 *elgamal.Ciphertext // C1 = G and C2 = -s*ea_pk, so adding Enc(0, s) makes only C2 the identity
}

// newRoutingDegenerateFixture builds the fixture under the election key 17.
func newRoutingDegenerateFixture(t *testing.T) routingDegenerateFixture {
	t.Helper()
	eaPK := &elgamal.PublicKey{Point: elgamal.PallasGenerator().Mul(new(curvey.ScalarPallas).New(17))}
	s := new(curvey.ScalarPallas).New(1234567)
	plain, err := elgamal.EncryptWithRandomness(eaPK, 15, new(curvey.ScalarPallas).New(99))
	require.NoError(t, err)
	cancelsC1, err := elgamal.EncryptWithRandomness(eaPK, 15, s.Neg())
	require.NoError(t, err)
	return routingDegenerateFixture{
		eaPK:      eaPK,
		roundID:   bytes.Repeat([]byte{0x0a}, types.RoundIDLen),
		s:         s,
		plain:     plain,
		cancelsC1: cancelsC1,
		cancelsC2: &elgamal.Ciphertext{C1: elgamal.PallasGenerator(), C2: eaPK.Point.Mul(s.Neg())},
	}
}

// TestRerandomizeRoutedBucketDegenerate checks that a zero rho, or one that
// leaves C1 or C2 at the identity, ends in ErrRoutingRerandomizerDegenerate
// after one hash, with no retry.
func TestRerandomizeRoutedBucketDegenerate(t *testing.T) {
	f := newRoutingDegenerateFixture(t)
	for _, tc := range []struct {
		name     string
		combined *elgamal.Ciphertext
		rho      curvey.Scalar
	}{
		{"zero rho", f.plain, new(curvey.ScalarPallas).Zero()},
		{"identity C1", f.cancelsC1, f.s},
		{"identity C2", f.cancelsC2, f.s},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			hash := func([]byte) curvey.Scalar {
				calls++
				return tc.rho
			}
			final, rho, err := rerandomizeRoutedBucket(hash, f.eaPK, f.roundID, 1, 0, tc.combined)
			require.ErrorIs(t, err, ErrRoutingRerandomizerDegenerate)
			require.Nil(t, final)
			require.Nil(t, rho)
			require.Equal(t, 1, calls)
		})
	}
}

// TestRouteProxyPoolsHaltsWhenRerandomizerDegenerate checks that a bucket
// whose rho is zero ends routing with ErrRoutingRerandomizerDegenerate, which
// EndBlock returns to halt the chain, with no retry and nothing written, even
// for a bucket computed before it: no tally changes, the round is not marked
// and no event is emitted. One delegate's pool routes into two buckets, and
// the second one fails.
func TestRouteProxyPoolsHaltsWhenRerandomizerDegenerate(t *testing.T) {
	f := newRoutingDegenerateFixture(t)
	key := storetypes.NewKVStoreKey(types.StoreKey)
	testCtx := testutil.DefaultContextWithDB(t, key, storetypes.NewTransientStoreKey("transient_test"))
	ctx := testCtx.Ctx.WithEventManager(sdk.NewEventManager())
	k := NewKeeper(runtime.NewKVStoreService(key), "sv1authority", log.NewNopLogger(), nil, nil)
	kv := k.OpenKVStore(ctx)
	round := proxytest.Round(f.roundID, 3, 3)
	round.EaPk = f.eaPK.Point.ToAffineCompressed()
	require.NoError(t, k.SetVoteRound(kv, round))
	pool, err := elgamal.MarshalCiphertext(f.plain)
	require.NoError(t, err)
	require.NoError(t, k.AddToTally(kv, f.roundID, types.PoolProposalID, 1, pool))
	require.NoError(t, k.SetDelegateBallot(kv, &types.DelegateBallotRecord{VoteRoundId: f.roundID, DelegateIndex: 1, Options: []uint32{2, 0}}))
	tallies := func() map[string][]byte {
		return proxytest.Values(t, kv, append(slices.Clone(types.TallyPrefix), f.roundID...))
	}
	before := tallies()

	calls := 0
	hash := func(preimage []byte) curvey.Scalar {
		calls++
		if calls == 2 {
			return new(curvey.ScalarPallas).Zero()
		}
		return new(curvey.ScalarPallas).Hash(preimage)
	}
	require.ErrorIs(t, k.routeProxyPools(ctx, round, hash), ErrRoutingRerandomizerDegenerate)
	require.Equal(t, 2, calls)
	require.Equal(t, before, tallies())
	require.False(t, round.ProxyDelegation.PoolsRouted)
	require.Empty(t, ctx.EventManager().Events())
}
