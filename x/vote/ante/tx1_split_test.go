//go:build redpallas && halo2

package ante_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/valargroup/vote-sdk/ffi/redpallas"
	"github.com/valargroup/vote-sdk/ffi/tx1"
	"github.com/valargroup/vote-sdk/ffi/zkp/halo2"
	"github.com/valargroup/vote-sdk/x/vote/ante"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

func TestSwitchedDeviceDelegation(t *testing.T) {
	testSwitchedDelegations(t,
		"ledger/receipt", "ledger/change", "ledger/mixed",
		"keystone/receipt", "keystone/change", "keystone/mixed",
	)
}

func TestCombinedChangeDelegation(t *testing.T) {
	testSwitchedDelegations(t, "wallet/combined-change")
}

// Each signed fixture starts with a funded note's nullifier for the
// substitution check, then the public inputs, effects, digest, signature and proof.
func testSwitchedDelegations(t *testing.T, fixtures ...string) {
	t.Helper()
	for _, fixture := range fixtures {
		t.Run(fixture, func(t *testing.T) {
			data, err := os.ReadFile(filepath.Join("testdata", "switched", fixture+".bin"))
			require.NoError(t, err)
			require.Greater(t, len(data), 32+1301)
			funded, b := data[:32], data[32:]
			sig := b[1237:1301]

			s := new(ValidateTestSuite)
			s.SetT(t)
			s.SetupTest()
			roundID := b[128:160]
			s.setupRound(roundID, activeEndTime)
			store := s.keeper.OpenKVStore(s.ctx)
			round, err := s.keeper.GetVoteRound(store, roundID)
			require.NoError(t, err)
			round.NcRoot = b[160:192]
			round.NullifierImtRoot = b[192:224]
			require.NoError(t, s.keeper.SetVoteRound(store, round))
			msg := &types.MsgDelegateVote{SignedNoteNullifier: b[:32], Rk: b[32:64], CmxNew: b[64:96], VanCmx: b[96:128], VoteRoundId: roundID, Tx1Effects: append([]byte(nil), b[384:1205]...), SpendAuthSig: sig, Proof: b[1301:]}
			for i := 224; i < 384; i += 32 {
				msg.GovNullifiers = append(msg.GovNullifiers, b[i:i+32])
			}
			opts := ante.ValidateOpts{SigVerifier: redpallas.NewVerifier(), ZKPVerifier: halo2.NewVerifier()}
			require.NoError(t, ante.ValidateVoteTx(s.ctx, msg, s.keeper, opts))
			digest, err := tx1.ComputeDelegationSighash(msg.Tx1Effects)
			require.NoError(t, err)
			require.Equal(t, b[1205:1237], digest)
			require.NoError(t, redpallas.VerifySpendAuthSig(msg.Rk, digest, sig))

			// A signature covering the synthetic input must fail for a funded note.
			require.NotEqual(t, msg.SignedNoteNullifier, funded)
			changed := append([]byte(nil), msg.Tx1Effects...)
			copy(changed[33:65], funded)
			payment, err := tx1.ComputeDelegationSighash(changed)
			require.NoError(t, err)
			require.NotEqual(t, payment, digest)
			require.Error(t, redpallas.VerifySpendAuthSig(msg.Rk, payment, sig))

			wrong := *msg
			wrong.VanCmx = append([]byte(nil), msg.VanCmx...)
			wrong.VanCmx[0] ^= 1
			require.ErrorIs(t, ante.ValidateVoteTx(s.ctx, &wrong, s.keeper, opts), types.ErrInvalidProof)
			other := append([]byte(nil), roundID...)
			other[0] ^= 1
			s.setupRound(other, activeEndTime)
			otherRound, err := s.keeper.GetVoteRound(store, other)
			require.NoError(t, err)
			otherRound.NcRoot = round.NcRoot
			otherRound.NullifierImtRoot = round.NullifierImtRoot
			require.NoError(t, s.keeper.SetVoteRound(store, otherRound))
			wrong = *msg
			wrong.VoteRoundId = other
			require.ErrorIs(t, ante.ValidateVoteTx(s.ctx, &wrong, s.keeper, opts), types.ErrInvalidProof)

			s.recordNullifier(types.NullifierTypeGov, roundID, msg.GovNullifiers[0])
			require.ErrorContains(t, ante.ValidateVoteTx(s.ctx, msg, s.keeper, opts), "nullifier already spent")
		})
	}
}
