package app_test

import (
	"testing"

	cmtproto "github.com/cometbft/cometbft/proto/tendermint/types"
	"github.com/stretchr/testify/require"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// TestRetireDelegateTx checks the delegate message path end to end with the
// gate open (docs/proxy-delegation/contracts-v1.md §1, §5.3): a
// MsgRetireDelegate signed by the entry's account in a zero-fee standard tx
// passes CheckTx and retires the entry, and a resend from the address, which
// then has no live entry, is refused in CheckTx with code 53.
func TestRetireDelegateTx(t *testing.T) {
	proxytest.SkipUnlessEnabled(t)
	ta := testutil.SetupTestApp(t)
	delegate := ta.ValidatorAccAddr()
	address := sdk.MustAccAddressFromBech32(delegate)
	ctx := ta.NewUncachedContext(false, cmtproto.Header{Height: ta.Height})
	k, kv := ta.VoteKeeper(), ta.VoteKeeper().OpenKVStore(ctx)
	require.NoError(t, k.SetProxyDelegateEntry(kv, &types.ProxyDelegateEntry{Index: 1, Address: address, Handle: "alice", ProofId: "1790000000000000000"}))
	require.NoError(t, k.SetProxyDelegateByAddress(kv, address, 1))
	require.NoError(t, k.SetProxyDelegateByHandle(kv, "alice", 1))
	ta.NextBlock()

	retire := ta.MustBuildSignedCeremonyTx(&types.MsgRetireDelegate{Creator: delegate})
	check := ta.CheckTxSync(retire)
	require.Zero(t, check.Code, check.Log)
	result := ta.DeliverVoteTx(retire)
	require.Zero(t, result.Code, result.Log)

	ctx = ta.NewUncachedContext(false, cmtproto.Header{Height: ta.Height})
	entry, err := k.GetProxyDelegateEntry(k.OpenKVStore(ctx), 1)
	require.NoError(t, err)
	require.Equal(t, types.DelegateStatusRetired, entry.Status)

	check = ta.CheckTxSync(ta.MustBuildSignedCeremonyTx(&types.MsgRetireDelegate{Creator: delegate}))
	require.Equal(t, types.ErrDelegateNotFound.ABCICode(), check.Code, check.Log)
	require.Equal(t, types.ModuleName, check.Codespace)
}
