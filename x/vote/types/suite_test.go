package types_test

import (
	"encoding/hex"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// TestEaPkDigestMatchesRust checks the Go digest against the value the Rust
// suite 1 code wrote into the shared fixture.
func TestEaPkDigestMatchesRust(t *testing.T) {
	raw, err := os.ReadFile("../../../ffi/zkp/testdata/suite1_vote.json")
	require.NoError(t, err)
	var f struct {
		RoundKey   string `json:"round_key"`
		EaPkDigest string `json:"ea_pk_digest"`
	}
	require.NoError(t, json.Unmarshal(raw, &f))
	key, err := hex.DecodeString(f.RoundKey)
	require.NoError(t, err)
	require.Equal(t, f.EaPkDigest, hex.EncodeToString(types.EaPkDigest(key)))
}
