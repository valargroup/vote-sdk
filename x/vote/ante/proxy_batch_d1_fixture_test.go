//go:build halo2 && redpallas && proxyenabled && proxyfixtures

package ante_test

import (
	"encoding/binary"
	"encoding/json"
	"os"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/testutil/proxyprover"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// TestWriteProxyD1Fixture signs TestRedPallasProxyBatchD1's batches with
// the test signer and writes the signatures to proxyD1FixturePath. Only
// `make proxy-fixtures` builds it, with the proxyfixtures tag.
func TestWriteProxyD1Fixture(t *testing.T) {
	secrets := map[uint64][32]byte{}
	f := proxyD1Fixture{RVpk: map[uint64][]byte{}}
	for _, seed := range []uint64{0x21, 0x22, 0x23} {
		var sk [32]byte
		binary.LittleEndian.PutUint64(sk[:], 0x5EC0_0000+seed)
		vk, _, err := proxyprover.Sign(sk, nil)
		require.NoError(t, err)
		secrets[seed], f.RVpk[seed] = sk, vk[:]
	}
	// sign signs msg's D1, or its batch_digest, with the keys of seeds.
	sign := func(msg *types.MsgProxyDelegationBatch, batchDigest bool, seeds ...uint64) [][]byte {
		digest, err := types.ComputeProxyDelegationBatchSighash(proxyAnteChainID, msg)
		if batchDigest {
			digest, err = types.ComputeProxyDelegationBatchDigest(proxyAnteChainID, msg)
		}
		require.NoError(t, err)
		var sigs [][]byte
		for _, seed := range seeds {
			_, sig, err := proxyprover.Sign(secrets[seed], digest)
			require.NoError(t, err)
			sigs = append(sigs, sig[:])
		}
		return sigs
	}
	batch, donor := proxyD1Batch(f.RVpk, 0x21, 0x22), proxyD1Batch(f.RVpk, 0x23)
	f.D1 = sign(batch, false, 0x21, 0x22)
	f.BatchDigest = sign(batch, true, 0x21, 0x22)
	f.Donor = sign(donor, false, 0x23)
	f.Grafted = sign(proxyD1Grafted(f.RVpk, donor), false, 0x21, 0x22)

	raw, err := json.MarshalIndent(f, "", "  ")
	require.NoError(t, err)
	require.NoError(t, os.MkdirAll("testdata", 0o755))
	require.NoError(t, os.WriteFile(proxyD1FixturePath, append(raw, '\n'), 0o644))
}
