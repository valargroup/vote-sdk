package keeper_test

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/stretchr/testify/suite"

	"cosmossdk.io/core/store"
	"cosmossdk.io/log"
	storetypes "cosmossdk.io/store/types"

	"github.com/cosmos/cosmos-sdk/runtime"
	"github.com/cosmos/cosmos-sdk/testutil"
	sdk "github.com/cosmos/cosmos-sdk/types"

	svtest "github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/keeper"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// These tests cover the proxy delegate registry
// (docs/proxy-delegation/contracts-v1.md §3.2, §5.3, §7, §8, §9) with
// the dormancy gate open, so they run only under -tags proxyenabled.

const (
	// proxyTestChainID is the suite's chain.
	proxyTestChainID = "zvote-1"
	// proxyTestTime is the suite's first block time.
	proxyTestTime uint64 = 1_790_000_000
	// proxyTestDay is one day in seconds.
	proxyTestDay uint64 = 86_400
)

// ProxyRegistryTestSuite runs registry messages and payloads against a
// fresh store.
type ProxyRegistryTestSuite struct {
	suite.Suite
	ctx       sdk.Context
	keeper    *keeper.Keeper
	accounts  *fakeAccountKeeper
	msgServer types.MsgServer
	queries   types.QueryServer
}

// TestProxyRegistryTestSuite runs the registry suite, which needs the gate
// open.
func TestProxyRegistryTestSuite(t *testing.T) {
	proxytest.SkipUnlessEnabled(t)
	suite.Run(t, new(ProxyRegistryTestSuite))
}

// SetupTest gives each test an empty store on chain zvote-1 at height 100
// and proxyTestTime.
func (s *ProxyRegistryTestSuite) SetupTest() {
	key := storetypes.NewKVStoreKey(types.StoreKey)
	tkey := storetypes.NewTransientStoreKey("transient_test")
	testCtx := testutil.DefaultContextWithDB(s.T(), key, tkey)
	s.ctx = testCtx.Ctx.WithChainID(proxyTestChainID).WithBlockHeight(100)
	s.setBlockTime(proxyTestTime)
	s.keeper = keeper.NewKeeper(runtime.NewKVStoreService(key), svtest.TestAuthority, log.NewNopLogger(), nil, nil)
	s.accounts = newFakeAccountKeeper()
	s.keeper.SetAccountKeeper(s.accounts)
	s.msgServer = keeper.NewMsgServerImpl(s.keeper)
	s.queries = keeper.NewQueryServerImpl(s.keeper)
}

// kv opens the vote store at the current context.
func (s *ProxyRegistryTestSuite) kv() store.KVStore {
	return s.keeper.OpenKVStore(s.ctx)
}

// blockTime returns the current block time in unix seconds.
func (s *ProxyRegistryTestSuite) blockTime() uint64 {
	return uint64(s.ctx.BlockTime().Unix())
}

// setBlockTime moves the context to unix time t.
func (s *ProxyRegistryTestSuite) setBlockTime(t uint64) {
	s.ctx = s.ctx.WithBlockTime(time.Unix(int64(t), 0).UTC())
}

// setParams stores params with the given max_delegates.
func (s *ProxyRegistryTestSuite) setParams(maxDelegates uint32) {
	s.Require().NoError(s.keeper.SetProxyDelegationParams(s.kv(), &types.ProxyDelegationParams{MaxDelegates: maxDelegates}))
}

// openRegistry stores params with room for 100 delegates.
func (s *ProxyRegistryTestSuite) openRegistry() {
	s.setParams(100)
}

// registration is manager A's register payload for the account
// proxytest.Address(account) and the X account handle.
func registration(account, handle string) *types.MsgRegisterDelegate {
	return proxytest.Registration(proxyManagerA, proxytest.Address(account), handle)
}

// registerNew executes the register payload for account and handle, and
// returns the new entry's index.
func (s *ProxyRegistryTestSuite) registerNew(account, handle string) uint32 {
	s.mustExecute(registration(account, handle))
	return s.addressOwner(account)
}

// retireMsg is the retirement signed by account.
func retireMsg(account string) *types.MsgRetireDelegate {
	return &types.MsgRetireDelegate{Creator: proxytest.Bech32(proxytest.Address(account))}
}

// retire runs msg through the ante's checks and the enabled handler as
// FinalizeBlock does: in a cache whose writes and events reach s.ctx only on
// success.
func (s *ProxyRegistryTestSuite) retire(msg *types.MsgRetireDelegate) (*types.MsgRetireDelegateResponse, error) {
	cacheCtx, write := s.ctx.CacheContext()
	if err := s.keeper.ValidateRetireDelegate(cacheCtx, msg); err != nil {
		return nil, err
	}
	resp, err := s.msgServer.RetireDelegate(cacheCtx, msg)
	if err == nil {
		write()
	}
	return resp, err
}

// setStatus stores entry index with the given status and reason, as a
// coordinator payload would leave it, keeping its address and handle records
// in step.
func (s *ProxyRegistryTestSuite) setStatus(index, status, reason uint32) {
	entry := s.entry(index)
	entry.Status, entry.StatusReason = status, reason
	kv := s.kv()
	s.Require().NoError(s.keeper.SetProxyDelegateEntry(kv, entry))
	addressKey, err := types.ProxyDelegateAddressKey(entry.Address)
	s.Require().NoError(err)
	if status == types.DelegateStatusRetired {
		s.Require().NoError(kv.Delete(addressKey))
		s.Require().NoError(kv.Delete(types.ProxyDelegateHandleKey(entry.Handle)))
	} else {
		s.Require().NoError(s.keeper.SetProxyDelegateByAddress(kv, entry.Address, index))
		s.Require().NoError(s.keeper.SetProxyDelegateByHandle(kv, entry.Handle, index))
	}
}

// entry returns stored entry index.
func (s *ProxyRegistryTestSuite) entry(index uint32) *types.ProxyDelegateEntry {
	entry, err := s.keeper.GetProxyDelegateEntry(s.kv(), index)
	s.Require().NoError(err)
	return entry
}

// addressOwner returns the live entry of account's address, or 0 if it has
// none.
func (s *ProxyRegistryTestSuite) addressOwner(account string) uint32 {
	index, _, err := s.keeper.GetProxyDelegateByAddress(s.kv(), proxytest.Address(account))
	s.Require().NoError(err)
	return index
}

// handleOwner returns the live entry of the X account handle, or 0 if it has
// none.
func (s *ProxyRegistryTestSuite) handleOwner(handle string) uint32 {
	index, _, err := s.keeper.GetProxyDelegateByHandle(s.kv(), handle)
	s.Require().NoError(err)
	return index
}

// nextIndex returns the stored next_index.
func (s *ProxyRegistryTestSuite) nextIndex() uint32 {
	next, err := s.keeper.GetProxyNextDelegateIndex(s.kv())
	s.Require().NoError(err)
	return next
}

// seedEntries stores n ACTIVE entries for fresh accounts at indices from,
// from+1, ..., with their address and handle records, and sets next_index
// after them, as earlier registrations would have.
func (s *ProxyRegistryTestSuite) seedEntries(from, n uint32) {
	kv := s.kv()
	for index := from; index < from+n; index++ {
		address := proxytest.Address(fmt.Sprintf("seeded/%d", index))
		handle := fmt.Sprintf("seeded_%d", index)
		s.Require().NoError(s.keeper.SetProxyDelegateEntry(kv, &types.ProxyDelegateEntry{
			Index:   index,
			Address: address,
			Handle:  handle,
			ProofId: "1790000000000000000",
		}))
		s.Require().NoError(s.keeper.SetProxyDelegateByAddress(kv, address, index))
		s.Require().NoError(s.keeper.SetProxyDelegateByHandle(kv, handle, index))
	}
	s.Require().NoError(s.keeper.SetProxyNextDelegateIndex(kv, from+n))
}

// requireNoRegistryKeys fails if the store holds any key under 0x1A.
func (s *ProxyRegistryTestSuite) requireNoRegistryKeys() {
	s.requireNoKeysUnder([]byte{0x1A})
}

// requireNoRegistrations fails if the store holds an entry, an address or
// handle record or next_index, as no failed registration may write.
func (s *ProxyRegistryTestSuite) requireNoRegistrations() {
	for _, prefix := range [][]byte{types.ProxyDelegateEntryPrefix, types.ProxyDelegateAddressPrefix, types.ProxyDelegateHandlePrefix, types.ProxyNextDelegateIndexKey} {
		s.requireNoKeysUnder(prefix)
	}
}

// requireNoKeysUnder fails if the store holds a key that starts with prefix.
func (s *ProxyRegistryTestSuite) requireNoKeysUnder(prefix []byte) {
	iter, err := s.kv().Iterator(prefix, types.PrefixEndBytes(prefix))
	s.Require().NoError(err)
	defer iter.Close()
	if iter.Valid() {
		s.Failf("unexpected key", "key %x under prefix %x", iter.Key(), prefix)
	}
}

// eventAttributes returns the attributes of the only event of type
// eventType, failing unless exactly one was emitted.
func eventAttributes(t *testing.T, events sdk.Events, eventType string) map[string]string {
	t.Helper()
	var found []sdk.Event
	for _, event := range events {
		if event.Type == eventType {
			found = append(found, event)
		}
	}
	require.Len(t, found, 1, "events of type %s", eventType)
	attributes := make(map[string]string, len(found[0].Attributes))
	for _, attribute := range found[0].Attributes {
		attributes[attribute.Key] = attribute.Value
	}
	return attributes
}
