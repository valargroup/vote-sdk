package types_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// validRegistryGenesis returns a registry as live state would export it:
// an ACTIVE entry, a SUSPENDED one, a RETIRED one and the ACTIVE entry that
// registered the retired one's address and handle again, and paused params.
func validRegistryGenesis() *types.GenesisState {
	entry := func(index uint32, account, handle string, status, reason uint32) *types.ProxyDelegateEntry {
		return &types.ProxyDelegateEntry{
			Index:            index,
			Address:          proxytest.Address(account),
			Handle:           handle,
			ProofId:          "1790000000000000000",
			Status:           status,
			StatusReason:     reason,
			RegisteredHeight: uint64(10 * index),
		}
	}
	return &types.GenesisState{
		ProxyDelegates: []*types.ProxyDelegateEntry{
			entry(1, "alice", "alice", types.DelegateStatusActive, 0),
			entry(2, "carol", "carol", types.DelegateStatusSuspended, 99),
			entry(3, "bob", "bob", types.DelegateStatusRetired, 0),
			entry(4, "bob", "bob", types.DelegateStatusActive, 0),
		},
		ProxyParams: &types.ProxyDelegationParams{ProxyDcPaused: true},
	}
}

// TestValidateProxyRegistryGenesis checks the import validation of
// contracts-v1 §9: the valid registries pass, and every broken invariant is
// refused, directly and through ValidateGenesisState.
func TestValidateProxyRegistryGenesis(t *testing.T) {
	require.NoError(t, types.ValidateProxyRegistryGenesis(validRegistryGenesis()))
	require.NoError(t, types.ValidateProxyRegistryGenesis(&types.GenesisState{}), "an empty registry")

	reordered := validRegistryGenesis()
	reordered.ProxyDelegates[0], reordered.ProxyDelegates[2] = reordered.ProxyDelegates[2], reordered.ProxyDelegates[0]
	require.NoError(t, types.ValidateProxyRegistryGenesis(reordered), "entries in any order")

	for _, c := range []struct {
		name   string
		mutate func(gs *types.GenesisState)
		want   string
	}{
		{"a gap in the indices", func(gs *types.GenesisState) { gs.ProxyDelegates[3].Index = 5 }, "with no gaps"},
		{"a repeated index", func(gs *types.GenesisState) { gs.ProxyDelegates[1].Index = 1 }, "duplicate index 1"},
		{"an address that is not 20 bytes", func(gs *types.GenesisState) { gs.ProxyDelegates[2].Address = make([]byte, 32) }, "address is 32 bytes"},
		{"two live entries for one address", func(gs *types.GenesisState) {
			gs.ProxyDelegates[1].Address = gs.ProxyDelegates[0].Address
		}, "a second live entry for address"},
		{"two live entries for one handle", func(gs *types.GenesisState) { gs.ProxyDelegates[1].Handle = "alice" }, `a second live entry for handle "alice"`},
		{"a handle that is not canonical", func(gs *types.GenesisState) { gs.ProxyDelegates[0].Handle = "Alice" }, "not canonical"},
		{"a proof id that is not canonical", func(gs *types.GenesisState) { gs.ProxyDelegates[1].ProofId = "0123" }, "leading zero"},
		{"an unknown status", func(gs *types.GenesisState) { gs.ProxyDelegates[0].Status = 3 }, "status is 3"},
	} {
		t.Run(c.name, func(t *testing.T) {
			gs := validRegistryGenesis()
			c.mutate(gs)
			require.ErrorContains(t, types.ValidateProxyRegistryGenesis(gs), c.want)

			full := validGenesis()
			full.ProxyDelegates, full.ProxyParams = gs.ProxyDelegates, gs.ProxyParams
			require.ErrorContains(t, types.ValidateGenesisState(full), c.want, "through ValidateGenesisState")
		})
	}
}
