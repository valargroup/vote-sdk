package types_test

import (
	"bytes"
	"testing"

	errorsmod "cosmossdk.io/errors"
	"github.com/stretchr/testify/require"

	svtest "github.com/valargroup/vote-sdk/testutil"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// TestExistingValidateBasicCodes checks the code that a stateless failure of
// each existing vote tag BaseApp validates (0x02, 0x03, 0x05, 0x06 and 0x07)
// reports, nested as each message nests it (contracts-v1 §0). BaseApp runs
// ValidateBasic before the vote ante, so while dormant the failure is
// ErrInvalidField reported as code 1 in codespace undefined, as today; with
// the gate open it reports code 9 in codespace vote with the same message.
func TestExistingValidateBasicCodes(t *testing.T) {
	roundID := bytes.Repeat([]byte{0x01}, 32)
	delegation := svtest.ValidDelegation(roundID, 0x11)
	delegation.Rk = make([]byte, 31)
	cast := svtest.ValidCastVote(roundID, 10, 0x12)
	cast.VoteAuthSig = make([]byte, 63)
	tally := svtest.ValidSubmitTally(roundID, svtest.TestAccAddr(1))
	tally.Creator = ""
	batch := validCastVoteBatch()
	batch.Votes[1].RVpk = make([]byte, 32)
	composite := validDelegateAndCast()
	composite.Delegation.VanCmx = make([]byte, 31)

	for name, c := range map[string]struct {
		err  error
		want string
	}{
		"0x02 delegate":          {delegation.ValidateBasic(), "invalid message field: rk must be 32 bytes, got 31"},
		"0x03 cast":              {cast.ValidateBasic(), "invalid message field: vote_auth_sig must be 64 bytes, got 63"},
		"0x05 tally":             {tally.ValidateBasic(), "invalid message field: creator cannot be empty"},
		"0x06 cast batch":        {batch.ValidateBasic(), "votes[1]: invalid message field: r_vpk must not be the identity point (all zeros)"},
		"0x07 delegate and cast": {composite.ValidateBasic(), "delegation: invalid message field: van_cmx must be 32 bytes, got 31"},
	} {
		t.Run(name, func(t *testing.T) {
			require.EqualError(t, c.err, c.want)
			if types.ProxyDelegationEnabled {
				requireInvalidField(t, c.err, "")
				return
			}
			require.ErrorIs(t, c.err, types.ErrInvalidField)
			codespace, code, _ := errorsmod.ABCIInfo(c.err, false)
			require.Equal(t, errorsmod.UndefinedCodespace, codespace)
			require.Equal(t, uint32(1), code)
		})
	}
}
