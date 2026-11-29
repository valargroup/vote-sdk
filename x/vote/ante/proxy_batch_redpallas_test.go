//go:build redpallas && proxyenabled

package ante_test

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/ffi/redpallas"
	"github.com/valargroup/vote-sdk/ffi/zkp"
	"github.com/valargroup/vote-sdk/testutil/proxytest"
	"github.com/valargroup/vote-sdk/x/vote/ante"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// proxyD1Fixture holds real RedPallas SpendAuth signatures for
// TestRedPallasProxyBatchD1, which `make proxy-fixtures` writes to
// testdata/proxy_batch_d1.json: each DC seed's r_vpk, then each case's
// signatures in DC order.
type proxyD1Fixture struct {
	RVpk        map[uint64][]byte `json:"r_vpk"`
	D1          [][]byte          `json:"d1"`           // batch 0x21, 0x22 over its D1
	BatchDigest [][]byte          `json:"batch_digest"` // the same batch over its batch_digest
	Donor       [][]byte          `json:"donor"`        // batch 0x23 over its D1
	Grafted     [][]byte          `json:"grafted"`      // batch 0x21, 0x22, donor DC over its D1
}

// proxyD1FixturePath is the signature fixture's path.
var proxyD1FixturePath = filepath.Join("testdata", "proxy_batch_d1.json")

// proxyD1Batch returns an anchored batch of the DCs with seeds, each with its
// r_vpk from keys.
func proxyD1Batch(keys map[uint64][]byte, seeds ...uint64) *types.MsgProxyDelegationBatch {
	msg := proxyAnteBatch(len(seeds), false)
	for i, seed := range seeds {
		msg.Dcs[i] = proxytest.DC(seed)
		msg.Dcs[i].RVpk = keys[seed]
	}
	return msg
}

// proxyD1Grafted returns batch 0x21, 0x22 with donor's DC appended.
func proxyD1Grafted(keys map[uint64][]byte, donor *types.MsgProxyDelegationBatch) *types.MsgProxyDelegationBatch {
	grafted := proxyD1Batch(keys, 0x21, 0x22)
	grafted.Dcs = append(grafted.Dcs, donor.Dcs[0])
	return grafted
}

// TestRedPallasProxyBatchD1 verifies real SpendAuth signatures over a
// two-DC batch's D1 through the ante with the FFI verifier (contracts-v1
// §4.1, §5.1 step 6), and rejects signatures over the batch_digest and a DC
// grafted from another batch.
func TestRedPallasProxyBatchD1(t *testing.T) {
	s := new(ValidateTestSuite)
	s.SetT(t)
	s.SetupTest()
	s.setupProxyBatchRound(func(*types.VoteRound) {})
	m := s.proxyModes()[0]
	opts := proxyOpts(m, redpallas.NewVerifier(), zkp.NewMockVerifier())
	validate := func(msg *types.MsgProxyDelegationBatch, sigs [][]byte) error {
		for i, sig := range sigs {
			msg.Dcs[i].VoteAuthSig = sig
		}
		return ante.ValidateVoteTx(m.ctx, msg, s.keeper, opts)
	}
	raw, err := os.ReadFile(proxyD1FixturePath)
	require.NoError(t, err)
	var f proxyD1Fixture
	require.NoError(t, json.Unmarshal(raw, &f))

	require.NoError(t, validate(proxyD1Batch(f.RVpk, 0x21, 0x22), f.D1))
	// A signature over the batch_digest, D1 without the expiry, is not one
	// over D1.
	s.requireVoteCode(validate(proxyD1Batch(f.RVpk, 0x21, 0x22), f.BatchDigest), types.ErrInvalidSignature)

	// A DC grafted from another batch keeps a signature over that batch's
	// D1, even when the receiving batch re-signs its own DCs.
	donor := proxyD1Batch(f.RVpk, 0x23)
	require.NoError(t, validate(donor, f.Donor))
	err = validate(proxyD1Grafted(f.RVpk, donor), f.Grafted)
	s.requireVoteCode(err, types.ErrInvalidSignature)
	require.ErrorContains(t, err, "dcs[2]")
}
