//go:build redpallas

package tx1

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestComputeDelegationSighashMatchesWalletFixtures(t *testing.T) {
	_, thisFile, _, ok := runtime.Caller(0)
	require.True(t, ok)
	for _, name := range []string{"delegation_tx1_effects_v1.json", "delegation_tx1_effects_v2.json"} {
		t.Run(name, func(t *testing.T) {
			path := filepath.Join(filepath.Dir(thisFile), "..", "..", "testutil", "testdata", name)
			data, err := os.ReadFile(path)
			require.NoError(t, err)

			var fixture struct {
				TX1Effects string `json:"tx1_effects"`
				Sighash    string `json:"sighash"`
			}
			require.NoError(t, json.Unmarshal(data, &fixture))
			effects, err := base64.StdEncoding.DecodeString(fixture.TX1Effects)
			require.NoError(t, err)
			expected, err := base64.StdEncoding.DecodeString(fixture.Sighash)
			require.NoError(t, err)

			actual, err := ComputeDelegationSighash(effects)
			require.NoError(t, err)
			require.Equal(t, expected, actual)
			if effects[0] == EffectsVersion {
				vote := bytes.Clone(effects)
				vote[0] = VoteEffectsVersion
				round, authority := bytes.Repeat([]byte{1}, 32), bytes.Repeat([]byte{2}, 32)
				msg, err := DelegationMessage(vote, round, authority)
				require.NoError(t, err)
				require.Equal(t, VoteEffectsVersion, vote[0])
				require.Equal(t, bytes.Join([][]byte{[]byte("ZcashVoteAuthV1!"), round, authority, expected}, nil), msg)
				_, err = DelegationMessage(vote, round[:31], authority)
				require.Error(t, err)
				_, err = DelegationMessage(vote, round, authority[:31])
				require.Error(t, err)
			}

			clear(effects[1+64 : 1+96])
			_, err = ComputeDelegationSighash(effects)
			require.ErrorContains(t, err, "invalid Ironwood action 0")
		})
	}
}
