package keeper_test

import (
	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// ---------------------------------------------------------------------------
// register payload (contracts-v1 §5.3)
// ---------------------------------------------------------------------------

// TestRegister checks a registration: it takes next_index, which moves on,
// writes the entry as ACTIVE with its address and handle records, creates
// the address's account, and emits delegate_registered.
func (s *ProxyRegistryTestSuite) TestRegister() {
	events := s.mustExecute(registration("alice", "alice"))

	s.requireEntry(&types.ProxyDelegateEntry{
		Index:            1,
		Address:          proxytest.Address("alice"),
		Handle:           "alice",
		ProofId:          "1790000000000000000",
		RegisteredHeight: 100,
	})
	s.Require().Equal(uint32(2), s.nextIndex())
	s.Require().Equal(uint32(1), s.addressOwner("alice"))
	s.Require().Equal(uint32(1), s.handleOwner("alice"))
	s.Require().Equal([]string{sdk.AccAddress(proxytest.Address("alice")).String()}, s.accounts.created)
	s.Require().Equal(map[string]string{
		types.AttributeKeyDelegateIndex: "1",
		types.AttributeKeyAddress:       proxytest.Bech32(proxytest.Address("alice")),
		types.AttributeKeyHandle:        "alice",
		types.AttributeKeyProofID:       "1790000000000000000",
	}, eventAttributes(s.T(), events, types.EventTypeDelegateRegistered))

	// An account that exists is kept.
	s.accounts.seedAccount(sdk.AccAddress(proxytest.Address("bob")).String())
	s.Require().Equal(uint32(2), s.registerNew("bob", "bob"))
	s.Require().Len(s.accounts.created, 1)
	s.Require().Equal(uint32(3), s.nextIndex())
}

// TestRegisterRegistryCap checks register step 1: next_index <= 2,000
// (ErrRegistryFull, 60). next_index counts retired entries too.
func (s *ProxyRegistryTestSuite) TestRegisterRegistryCap() {
	s.Require().NoError(s.keeper.SetProxyNextDelegateIndex(s.kv(), types.MaxDelegates))
	s.Require().Equal(types.MaxDelegates, s.registerNew("a", "a"))
	proxytest.RequireCode(s.T(), s.execute(registration("b", "b")).err, types.ErrRegistryFull, 60)
	s.Require().Equal(types.MaxDelegates+1, s.nextIndex())
}

// TestRegisterOneLiveEntryPerHandleAndAddress checks register steps 2 and 3:
// a handle (ErrHandleTaken, 62), then an address (ErrDelegateAddressInUse,
// 61), with an ACTIVE or SUSPENDED entry cannot be registered again, and once
// the entry retires both register again under a new index (D1).
func (s *ProxyRegistryTestSuite) TestRegisterOneLiveEntryPerHandleAndAddress() {
	d := s.registerNew("alice", "alice")

	for _, status := range []uint32{types.DelegateStatusActive, types.DelegateStatusSuspended} {
		s.setStatus(d, status, 0)
		proxytest.RequireCode(s.T(), s.execute(registration("alice/2", "alice")).err, types.ErrHandleTaken, 62)
		proxytest.RequireCode(s.T(), s.execute(registration("alice", "alice_2")).err, types.ErrDelegateAddressInUse, 61)
		proxytest.RequireCode(s.T(), s.execute(registration("alice", "alice")).err, types.ErrHandleTaken, 62)
	}
	s.Require().Equal(uint32(2), s.nextIndex())

	s.setStatus(d, types.DelegateStatusRetired, types.DelegateStatusReasonKeyLost)
	s.Require().Equal(uint32(2), s.registerNew("alice", "alice"))
	s.Require().Equal(uint32(2), s.handleOwner("alice"))
	s.Require().Equal(types.DelegateStatusRetired, s.entry(d).Status)
}
