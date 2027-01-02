//go:build redpallas && halo2

package ante_test

import (
	"os"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/valargroup/vote-sdk/ffi/redpallas"
	"github.com/valargroup/vote-sdk/ffi/tx1"
	"github.com/valargroup/vote-sdk/ffi/zkp/halo2"
	"github.com/valargroup/vote-sdk/x/vote/ante"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// Both simulators signed the same switched-note delegation. The fixture is
// the proof's 12 public fields, effects, digest, Keystone signature and proof.
func TestSwitchedDeviceDelegation(t *testing.T) {
	b, err := os.ReadFile("testdata/switched_delegation.bin")
	require.NoError(t, err)
	ledger, err := os.ReadFile("testdata/ledger_vote.bin")
	require.NoError(t, err)
	for device, sig := range map[string][]byte{"Ledger": ledger, "Keystone": b[1237:1301]} {
		t.Run(device, func(t *testing.T) {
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
			msg.Tx1Effects[0] = tx1.EffectsVersion
			digest, err := tx1.ComputeDelegationSighash(msg.Tx1Effects)
			require.NoError(t, err)
			require.Equal(t, b[1205:1237], digest)
			require.ErrorContains(t, redpallas.VerifySpendAuthSig(msg.Rk, digest, sig), "verification failed")
			require.ErrorIs(t, ante.ValidateVoteTx(s.ctx, msg, s.keeper, opts), types.ErrInvalidSignature)
		})
	}
}
