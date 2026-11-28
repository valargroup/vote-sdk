package keeper_test

import (
	"bytes"
	"encoding/hex"
	"fmt"
	"time"

	"google.golang.org/protobuf/proto"

	errorsmod "cosmossdk.io/errors"

	sdk "github.com/cosmos/cosmos-sdk/types"

	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// These tests cover MsgSubmitDelegateBallot
// (docs/proxy-delegation/contracts-v1.md §5.3, §6, §7) with the dormancy gate
// open.

var (
	// ballotRoundA and ballotRoundB are the rounds of the ballot tests.
	ballotRoundA = bytes.Repeat([]byte{0xB1}, 32)
	ballotRoundB = bytes.Repeat([]byte{0xB2}, 32)
)

// proxyRound returns an ACTIVE proxy round created at createdAt and ending
// ten days after proxyTestTime, with three proposals of 2, 3 and 4 options.
func proxyRound(roundID []byte, createdAt uint64) *types.VoteRound {
	round := proxytest.Round(roundID, 2, 3, 4)
	round.CreatedAtTime = createdAt
	round.VoteEndTime = proxyTestTime + 10*proxyTestDay
	return round
}

// setRound stores round.
func (s *ProxyRegistryTestSuite) setRound(round *types.VoteRound) {
	s.Require().NoError(s.keeper.SetVoteRound(s.kv(), round))
}

// updateRound applies mutate to stored round roundID.
func (s *ProxyRegistryTestSuite) updateRound(roundID []byte, mutate func(*types.VoteRound)) {
	round, err := s.keeper.GetVoteRound(s.kv(), roundID)
	s.Require().NoError(err)
	mutate(round)
	s.setRound(round)
}

// ballotMsg is account's ballot of options in round roundID.
func ballotMsg(account string, roundID []byte, options ...uint32) *types.MsgSubmitDelegateBallot {
	return &types.MsgSubmitDelegateBallot{Creator: proxytest.Bech32(proxytest.Address(account)), VoteRoundId: roundID, Options: options}
}

// submit runs msg through the ante's checks and the enabled handler as
// FinalizeBlock does: in a cache whose writes and events reach s.ctx only on
// success.
func (s *ProxyRegistryTestSuite) submit(msg *types.MsgSubmitDelegateBallot) (*types.MsgSubmitDelegateBallotResponse, error) {
	cacheCtx, write := s.ctx.CacheContext()
	if err := s.keeper.ValidateSubmitDelegateBallot(cacheCtx, msg); err != nil {
		return nil, err
	}
	resp, err := s.msgServer.SubmitDelegateBallot(cacheCtx, msg)
	if err == nil {
		write()
	}
	return resp, err
}

// mustSubmit submits msg and returns the delegate index it stored a ballot
// for.
func (s *ProxyRegistryTestSuite) mustSubmit(msg *types.MsgSubmitDelegateBallot) uint32 {
	resp, err := s.submit(msg)
	s.Require().NoError(err)
	return resp.DelegateIndex
}

// ballots returns round roundID's stored ballots in index order.
func (s *ProxyRegistryTestSuite) ballots(roundID []byte) []*types.DelegateBallotRecord {
	var ballots []*types.DelegateBallotRecord
	s.Require().NoError(s.keeper.IterateDelegateBallots(s.kv(), roundID, 0, func(ballot *types.DelegateBallotRecord) bool {
		ballots = append(ballots, ballot)
		return false
	}))
	return ballots
}

// requireBallotCode fails unless msg is refused with want, whose registered
// code is code, by the ante's checks in CheckTx and FinalizeBlock and by the
// handler, and no ballot is stored for its round.
func (s *ProxyRegistryTestSuite) requireBallotCode(msg *types.MsgSubmitDelegateBallot, want *errorsmod.Error, code uint32) {
	s.T().Helper()
	before := s.ballots(msg.VoteRoundId)
	proxytest.RequireCode(s.T(), s.keeper.ValidateSubmitDelegateBallot(s.ctx.WithIsCheckTx(true), msg), want, code)
	proxytest.RequireCode(s.T(), s.keeper.ValidateSubmitDelegateBallot(s.ctx, msg), want, code)
	_, err := s.msgServer.SubmitDelegateBallot(s.ctx, msg)
	proxytest.RequireCode(s.T(), err, want, code)
	s.Require().Equal(before, s.ballots(msg.VoteRoundId))
}

// ---------------------------------------------------------------------------
// Accepted ballots
// ---------------------------------------------------------------------------

// TestDelegateBallot checks an accepted ballot: the ante's checks leave the
// store alone, and the handler stores the record at 0x1B round d as
// deterministic protobuf, emits delegate_ballot and returns d.
func (s *ProxyRegistryTestSuite) TestDelegateBallot() {
	s.openRegistry()
	d := s.registerNew("alice", "alice")
	s.setRound(proxyRound(ballotRoundA, proxyTestTime))
	msg := ballotMsg("alice", ballotRoundA, 1, 2, 3)

	s.Require().NoError(s.keeper.ValidateSubmitDelegateBallot(s.ctx.WithIsCheckTx(true), msg))
	s.Require().NoError(s.keeper.ValidateSubmitDelegateBallot(s.ctx.WithIsReCheckTx(true), msg))
	s.Require().NoError(s.keeper.ValidateSubmitDelegateBallot(s.ctx, msg))
	s.Require().Empty(s.ballots(ballotRoundA), "the ante writes nothing")

	s.ctx = s.ctx.WithEventManager(sdk.NewEventManager())
	resp, err := s.submit(msg)
	s.Require().NoError(err)
	s.Require().Equal(d, resp.DelegateIndex)

	want := &types.DelegateBallotRecord{VoteRoundId: ballotRoundA, DelegateIndex: d, Options: []uint32{1, 2, 3}, Height: 100}
	ballots := s.ballots(ballotRoundA)
	s.Require().Len(ballots, 1)
	s.Require().True(proto.Equal(want, ballots[0]))
	key, err := types.DelegateBallotKey(ballotRoundA, d)
	s.Require().NoError(err)
	stored, err := s.kv().Get(key)
	s.Require().NoError(err)
	wantBytes, err := proto.MarshalOptions{Deterministic: true}.Marshal(want)
	s.Require().NoError(err)
	s.Require().Equal(wantBytes, stored)

	s.Require().Equal(map[string]string{
		types.AttributeKeyRoundID:       hex.EncodeToString(ballotRoundA),
		types.AttributeKeyDelegateIndex: fmt.Sprint(d),
		types.AttributeKeyOptions:       "1,2,3",
	}, eventAttributes(s.T(), s.ctx.EventManager().Events(), types.EventTypeDelegateBallot))
}

// TestDelegateBallotMidRoundRegistrant checks that a delegate registered
// after the round was created can ballot in it: the round's creation time
// plays no part.
func (s *ProxyRegistryTestSuite) TestDelegateBallotMidRoundRegistrant() {
	s.openRegistry()
	s.setRound(proxyRound(ballotRoundA, proxyTestTime-proxyTestDay))
	s.setBlockTime(proxyTestTime + 3600)
	s.registerNew("alice", "alice")
	s.mustSubmit(ballotMsg("alice", ballotRoundA, 1, 0, 2))
	s.Require().Len(s.ballots(ballotRoundA), 1)
}

// TestDelegateBallotIgnoresPause checks that proxy_dc_paused does not affect
// ballots (§5.3).
func (s *ProxyRegistryTestSuite) TestDelegateBallotIgnoresPause() {
	s.openRegistry()
	s.registerNew("alice", "alice")
	params, err := s.keeper.GetProxyDelegationParams(s.kv())
	s.Require().NoError(err)
	params.ProxyDcPaused = true
	s.Require().NoError(s.keeper.SetProxyDelegationParams(s.kv(), params))
	s.setRound(proxyRound(ballotRoundA, proxyTestTime))
	s.mustSubmit(ballotMsg("alice", ballotRoundA, 0, 0, 0))
	s.Require().Len(s.ballots(ballotRoundA), 1)
}

// TestDelegateBallotOnePerRoundAndDelegate checks that ballots are keyed by
// (round, d): one delegate ballots in two rounds and two delegates in one.
func (s *ProxyRegistryTestSuite) TestDelegateBallotOnePerRoundAndDelegate() {
	s.openRegistry()
	a, b := s.registerNew("alice", "alice"), s.registerNew("bob", "bob")
	s.setRound(proxyRound(ballotRoundA, proxyTestTime))
	s.setRound(proxyRound(ballotRoundB, proxyTestTime))
	s.Require().Equal(b, s.mustSubmit(ballotMsg("bob", ballotRoundA, 1, 1, 1)))
	s.Require().Equal(a, s.mustSubmit(ballotMsg("alice", ballotRoundA, 0, 1, 2)))
	s.mustSubmit(ballotMsg("alice", ballotRoundB, 1, 2, 3))

	var indices []uint32
	for _, ballot := range s.ballots(ballotRoundA) {
		indices = append(indices, ballot.DelegateIndex)
	}
	s.Require().Equal([]uint32{a, b}, indices, "in index order")
	s.Require().Len(s.ballots(ballotRoundB), 1)
	s.Require().Equal([]uint32{1, 2, 3}, s.ballots(ballotRoundB)[0].Options)
}

// ---------------------------------------------------------------------------
// The stored-ballot check and the check order
// ---------------------------------------------------------------------------

// TestDelegateBallotSecondBallot checks that a second ballot for (round, d),
// identical or not, is ErrDelegateBallotExists (57), and the first stands.
func (s *ProxyRegistryTestSuite) TestDelegateBallotSecondBallot() {
	s.openRegistry()
	s.registerNew("alice", "alice")
	s.setRound(proxyRound(ballotRoundA, proxyTestTime))
	first := ballotMsg("alice", ballotRoundA, 0, 1, 2)
	s.mustSubmit(first)
	landed := s.ballots(ballotRoundA)

	s.requireBallotCode(first, types.ErrDelegateBallotExists, 57)
	s.requireBallotCode(ballotMsg("alice", ballotRoundA, 1, 2, 3), types.ErrDelegateBallotExists, 57)
	s.Require().Equal(landed, s.ballots(ballotRoundA))
}

// TestDelegateBallotCheckOrder checks that when several ballot checks fail,
// the first in §5.3's order decides the code.
func (s *ProxyRegistryTestSuite) TestDelegateBallotCheckOrder() {
	closeRound := func(r *types.VoteRound) {
		r.Status, r.ProxyDelegation = types.SessionStatus_SESSION_STATUS_TALLYING, nil
	}
	for _, c := range []struct {
		name     string
		setup    func()
		msg      *types.MsgSubmitDelegateBallot
		wantErr  *errorsmod.Error
		wantCode uint32
	}{
		{"round before everything", func() {}, ballotMsg("mallory", ballotRoundB, 7), types.ErrRoundNotFound, 3},
		{"live entry before the round status and options", func() { s.updateRound(ballotRoundA, closeRound) },
			ballotMsg("mallory", ballotRoundA, 9), types.ErrDelegateNotFound, 53},
		{"stored ballot before the round status, flag, suspension and options", func() {
			s.mustSubmit(ballotMsg("alice", ballotRoundA, 0, 0, 0))
			s.updateRound(ballotRoundA, closeRound)
			s.setStatus(1, types.DelegateStatusSuspended, 1)
		}, ballotMsg("alice", ballotRoundA, 9), types.ErrDelegateBallotExists, 57},
		{"round status before the flag", func() { s.updateRound(ballotRoundA, closeRound) },
			ballotMsg("alice", ballotRoundA, 0, 0, 0), types.ErrRoundNotActive, 4},
		{"vote_end_time before the flag", func() {
			s.updateRound(ballotRoundA, func(r *types.VoteRound) { r.ProxyDelegation = nil })
			s.setBlockTime(proxyTestTime + 10*proxyTestDay)
		}, ballotMsg("alice", ballotRoundA, 0, 0, 0), types.ErrRoundNotActive, 4},
		{"flag before the suspension", func() {
			s.updateRound(ballotRoundA, func(r *types.VoteRound) { r.ProxyDelegation = nil })
			s.setStatus(1, types.DelegateStatusSuspended, 1)
		}, ballotMsg("alice", ballotRoundA, 0, 0, 0), types.ErrProxyDelegationDisabled, 69},
		{"suspension before the options", func() { s.setStatus(1, types.DelegateStatusSuspended, 1) },
			ballotMsg("alice", ballotRoundA, 9), types.ErrDelegateSuspended, 54},
		{"a retired entry is no live entry", func() { s.setStatus(1, types.DelegateStatusRetired, 2) },
			ballotMsg("alice", ballotRoundA, 0, 0, 0), types.ErrDelegateNotFound, 53},
	} {
		s.Run(c.name, func() {
			s.SetupTest()
			s.openRegistry()
			s.Require().Equal(uint32(1), s.registerNew("alice", "alice"))
			s.setRound(proxyRound(ballotRoundA, proxyTestTime))
			c.setup()
			s.requireBallotCode(c.msg, c.wantErr, c.wantCode)
		})
	}
}

// ---------------------------------------------------------------------------
// The round, entry and option checks
// ---------------------------------------------------------------------------

// TestDelegateBallotRoundChecks checks ballot step 5 (§5.3): the round must
// be ACTIVE with the block time before vote_end_time, and have the proxy
// flag.
func (s *ProxyRegistryTestSuite) TestDelegateBallotRoundChecks() {
	endTime := proxyTestTime + 10*proxyTestDay
	for _, c := range []struct {
		name      string
		blockTime uint64
		mutate    func(*types.VoteRound)
		wantErr   *errorsmod.Error
		wantCode  uint32
	}{
		{"one second before vote_end_time", endTime - 1, func(*types.VoteRound) {}, nil, 0},
		{"at vote_end_time", endTime, func(*types.VoteRound) {}, types.ErrRoundNotActive, 4},
		{"PENDING", proxyTestTime, func(r *types.VoteRound) { r.Status = types.SessionStatus_SESSION_STATUS_PENDING }, types.ErrRoundNotActive, 4},
		{"field 31 not enabled", proxyTestTime, func(r *types.VoteRound) { r.ProxyDelegation.Enabled = false }, types.ErrProxyDelegationDisabled, 69},
	} {
		s.Run(c.name, func() {
			s.SetupTest()
			s.openRegistry()
			s.registerNew("alice", "alice")
			round := proxyRound(ballotRoundA, proxyTestTime)
			c.mutate(round)
			s.setRound(round)
			s.setBlockTime(c.blockTime)
			msg := ballotMsg("alice", ballotRoundA, 0, 0, 0)
			if c.wantErr == nil {
				s.mustSubmit(msg)
				return
			}
			s.requireBallotCode(msg, c.wantErr, c.wantCode)
		})
	}
}

// TestDelegateBallotUnsetBlockTime checks the vote_end_time check right after
// a restart, when CheckTx runs with the header time unset: CheckTx and
// RecheckTx skip it, as ValidateRoundForVoting does, and FinalizeBlock never
// does.
func (s *ProxyRegistryTestSuite) TestDelegateBallotUnsetBlockTime() {
	s.openRegistry()
	s.registerNew("alice", "alice")
	s.setRound(proxyRound(ballotRoundA, proxyTestTime))
	msg := ballotMsg("alice", ballotRoundA, 0, 0, 0)

	unset := s.ctx.WithBlockTime(time.Time{})
	s.Require().Negative(unset.BlockTime().Unix())
	s.Require().NoError(s.keeper.ValidateSubmitDelegateBallot(unset.WithIsCheckTx(true), msg))
	s.Require().NoError(s.keeper.ValidateSubmitDelegateBallot(unset.WithIsReCheckTx(true), msg))
	proxytest.RequireCode(s.T(), s.keeper.ValidateSubmitDelegateBallot(unset, msg), types.ErrRoundNotActive, 4)
	s.Require().Empty(s.ballots(ballotRoundA))
}

// TestDelegateBallotEntryChecks checks that a SUSPENDED entry (54) ballots
// again once the suspension is lifted (§5.3 step 6).
func (s *ProxyRegistryTestSuite) TestDelegateBallotEntryChecks() {
	s.openRegistry()
	d := s.registerNew("alice", "alice")
	s.setRound(proxyRound(ballotRoundA, proxyTestTime))

	s.setStatus(d, types.DelegateStatusSuspended, 3)
	s.requireBallotCode(ballotMsg("alice", ballotRoundA, 0, 0, 0), types.ErrDelegateSuspended, 54)
	s.setStatus(d, types.DelegateStatusActive, 0)
	s.mustSubmit(ballotMsg("alice", ballotRoundA, 0, 0, 0))
}

// TestDelegateBallotOptions checks that the handler refuses a ballot the
// option rule rejects with ErrInvalidBallot (58) on a round whose proposals
// have 2, 3 and 4 options. types.TestValidateDelegateBallotOptions covers
// the rule.
func (s *ProxyRegistryTestSuite) TestDelegateBallotOptions() {
	s.openRegistry()
	s.registerNew("alice", "alice")
	s.setRound(proxyRound(ballotRoundA, proxyTestTime))

	for _, options := range [][]uint32{
		{0},
		{0, 0, 4},
	} {
		s.Run(fmt.Sprint(options), func() {
			s.requireBallotCode(ballotMsg("alice", ballotRoundA, options...), types.ErrInvalidBallot, 58)
		})
	}
	s.mustSubmit(ballotMsg("alice", ballotRoundA, 1, 2, 3))
}
