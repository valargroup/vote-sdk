//go:build halo2 && redpallas && proxyenabled && proxyfixtures

package proxyprover_test

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"testing"

	"github.com/mikelodder7/curvey"
	"github.com/stretchr/testify/require"

	"github.com/valargroup/vote-sdk/crypto/elgamal"
	"github.com/valargroup/vote-sdk/ffi/votetree"
	"github.com/valargroup/vote-sdk/ffi/zkp"
	"github.com/valargroup/vote-sdk/ffi/zkp/halo2"
	"github.com/valargroup/vote-sdk/testutil/proxyprover"
	"github.com/valargroup/vote-sdk/testutil/proxytest"
)

// TestWriteZKP4Fixtures proves the ZKP4 fixtures that the FFI and ante tests
// verify and writes them to ffi/zkp/testdata. Only `make proxy-fixtures`
// builds it, with the proxyfixtures tag:
//   - proxy_delegation_anchored.bin, a batch's first DC, spends a VAN at
//     position 2 of a four-leaf tree at anchor height 1,234;
//   - proxy_delegation_single_share.bin, that batch's second DC in the
//     single-share layout, spends the first DC's successor VAN against its
//     SingleLeafRoot at the same anchor height;
//   - proxy_delegation_registration.bin, a DC after a registration, spends
//     the registration's VAN against its SingleLeafRoot at anchor 0.
func TestWriteZKP4Fixtures(t *testing.T) {
	fp := func(v uint64) []byte {
		b := make([]byte, 32)
		binary.LittleEndian.PutUint64(b, v)
		return b
	}
	roundID, eaPk := [32]byte(fp(0xCAFE)), [32]byte{}
	copy(eaPk[:], elgamal.PallasGenerator().Mul(new(curvey.ScalarPallas).New(42)).ToAffineCompressed())
	van := func(ballots, rand uint64) proxyprover.VAN {
		return proxyprover.VAN{KeySeed: [32]byte(bytes.Repeat([]byte{0x42}, 32)), Ballots: ballots, Rand: [32]byte(fp(rand)), RoundID: roundID}
	}

	dcs := map[string]*proxyprover.Delegation{}
	for _, s := range []struct {
		name          string
		van           proxyprover.VAN
		before, after []uint64
		anchor        uint64
		w             proxyprover.DelegationWitness
	}{
		{"proxy_delegation_anchored.bin", van(10_000, 0xDEAD), []uint64{1_001, 1_002}, []uint64{1_004}, 1_234,
			proxyprover.DelegationWitness{Alpha: 7, DelegateIndex: 2, Ballots: 4_800, Slot: 0, Seed: [32]byte(bytes.Repeat([]byte{0xA1}, 32))}},
		{"proxy_delegation_single_share.bin", van(10_000-4_800, 0xDEAD), nil, nil, 1_234,
			proxyprover.DelegationWitness{Alpha: 9, DelegateIndex: 5, Ballots: 1_000, Slot: 1, Seed: [32]byte(bytes.Repeat([]byte{0xC3}, 32)), SingleShare: true}},
		{"proxy_delegation_registration.bin", van(25_000, 0xBEEF), nil, nil, 0,
			proxyprover.DelegationWitness{Alpha: 8, DelegateIndex: 1, Ballots: 12_345, Slot: 0, Seed: [32]byte(bytes.Repeat([]byte{0xB2}, 32))}},
	} {
		spent, err := s.van.Commitment()
		require.NoError(t, err)
		var leaves [][]byte
		for _, leaf := range s.before {
			leaves = append(leaves, fp(leaf))
		}
		leaves = append(leaves, spent[:])
		for _, leaf := range s.after {
			leaves = append(leaves, fp(leaf))
		}
		tree, err := votetree.NewEphemeralTreeHandle()
		require.NoError(t, err)
		require.NoError(t, tree.AppendBatch(leaves))
		require.NoError(t, tree.Checkpoint(1))
		root, err := tree.Root()
		require.NoError(t, err)
		s.w.VAN, s.w.AnchorHeight, s.w.EaPk = s.van, s.anchor, eaPk
		s.w.MerklePath, err = tree.Path(uint64(len(s.before)), 1)
		tree.Close()
		require.NoError(t, err)

		d, err := proxyprover.ProveDelegation(s.w)
		require.NoError(t, err)
		require.Equal(t, root, d.Root[:], "%s: the circuit's root is the chain tree's", s.name)
		f := proxytest.ZKP4Fixture{Proof: d.Proof, SpentVan: spent[:], Inputs: zkp.ProxyDelegationInputs{
			VanNullifier: d.VanNullifier[:], RVpk: d.RVpk[:], VoteAuthorityNoteNew: d.VoteAuthorityNoteNew[:],
			ProxyDelegationCommitment: d.DC[:], VoteCommTreeRoot: d.Root[:], AnchorHeight: s.anchor,
			VoteRoundId: roundID[:], EaPk: eaPk[:], DcSlotNullifier: d.DcSlotNullifier[:],
		}}
		require.NoError(t, halo2.VerifyProxyDelegationProof(f.Proof, f.Inputs), s.name)
		require.NoError(t, os.WriteFile(filepath.Join("..", "..", "ffi", "zkp", "testdata", s.name), f.Encode(), 0o644))
		dcs[s.name] = d
	}
	single, err := van(10_000-4_800, 0xDEAD).Commitment()
	require.NoError(t, err)
	require.Equal(t, dcs["proxy_delegation_anchored.bin"].VoteAuthorityNoteNew, single, "the second DC spends the first DC's successor VAN")
}
