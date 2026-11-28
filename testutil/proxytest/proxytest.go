// Package proxytest holds the fixtures the proxy delegation tests share:
// deterministic addresses and scalars, proxy rounds, delegate registrations
// and store dumps. It imports neither the keeper nor the app, so the keeper's internal
// tests can use it too.
package proxytest

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"testing"

	"github.com/mikelodder7/curvey"
	"github.com/stretchr/testify/require"

	"cosmossdk.io/core/store"
	errorsmod "cosmossdk.io/errors"

	"github.com/valargroup/vote-sdk/crypto/elgamal"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// SkipUnlessDormant skips t unless the proxy delegation gate is closed, the
// default build. Its twin SkipUnlessEnabled covers the proxyenabled build.
func SkipUnlessDormant(t testing.TB) {
	t.Helper()
	if types.ProxyDelegationEnabled {
		t.Skip("covers the dormant gate; this build sets proxyenabled")
	}
}

// SkipUnlessEnabled skips t unless the proxy delegation gate is open, which
// only the proxyenabled build tag does.
func SkipUnlessEnabled(t testing.TB) {
	t.Helper()
	if !types.ProxyDelegationEnabled {
		t.Skip("covers the open gate; run with -tags proxyenabled")
	}
}

// Address derives a deterministic 20-byte account address from label.
func Address(label string) []byte {
	sum := sha256.Sum256([]byte("vote-sdk proxy test/" + label))
	return sum[:types.DelegateAddressLen]
}

// Bech32 returns the canonical sv1 string of a 20-byte address.
func Bech32(address []byte) string {
	s, err := types.FormatDelegateAddress(address)
	if err != nil {
		panic(err)
	}
	return s
}

// Registration returns creator's register payload for the account address
// with the X account handle and a fixed proof post.
func Registration(creator string, address []byte, handle string) *types.MsgRegisterDelegate {
	return &types.MsgRegisterDelegate{
		Creator: creator,
		Address: Bech32(address),
		Handle:  handle,
		ProofId: "1790000000000000000",
	}
}

// Scalar derives a fixed Pallas scalar from label.
func Scalar(label string) curvey.Scalar {
	return new(curvey.ScalarPallas).Hash([]byte("vote-sdk proxy test/" + label))
}

// ElectionKey returns the election key pair whose secret is Scalar(label).
func ElectionKey(label string) (*elgamal.SecretKey, *elgamal.PublicKey) {
	sk := Scalar(label)
	return &elgamal.SecretKey{Scalar: sk}, &elgamal.PublicKey{Point: elgamal.PallasGenerator().Mul(sk)}
}

// Proposals returns proposals 1..n, proposal i with optionCounts[i-1]
// options.
func Proposals(optionCounts ...int) []*types.Proposal {
	proposals := make([]*types.Proposal, len(optionCounts))
	for i, n := range optionCounts {
		proposal := &types.Proposal{Id: uint32(i + 1), Title: fmt.Sprintf("Proposal %d", i+1)}
		for o := 0; o < n; o++ {
			proposal.Options = append(proposal.Options, &types.VoteOption{Index: uint32(o), Label: fmt.Sprintf("Option %d", o)})
		}
		proposals[i] = proposal
	}
	return proposals
}

// Round returns an ACTIVE proxy round roundID, created with next_index 1,
// with Proposals(optionCounts...). Callers set its key and times.
func Round(roundID []byte, optionCounts ...int) *types.VoteRound {
	return &types.VoteRound{
		VoteRoundId:     roundID,
		Status:          types.SessionStatus_SESSION_STATUS_ACTIVE,
		Proposals:       Proposals(optionCounts...),
		ProxyDelegation: &types.ProxyDelegationRoundState{Enabled: true, NextDelegateIndexAtCreation: 1},
	}
}

// Values returns every key and value in kv under the given prefixes, by raw
// key.
func Values(t testing.TB, kv store.KVStore, prefixes ...[]byte) map[string][]byte {
	t.Helper()
	values := map[string][]byte{}
	for _, prefix := range prefixes {
		iter, err := kv.Iterator(prefix, types.PrefixEndBytes(prefix))
		require.NoError(t, err)
		for ; iter.Valid(); iter.Next() {
			values[string(iter.Key())] = bytes.Clone(iter.Value())
		}
		require.NoError(t, iter.Close())
	}
	return values
}

// RequireCode fails unless err is want, whose registered code is code, and
// that code surfaces through ABCIInfo in codespace vote (contracts-v1 §0,
// §6).
func RequireCode(t testing.TB, err error, want *errorsmod.Error, code uint32) {
	t.Helper()
	require.ErrorIs(t, err, want)
	require.Equal(t, code, want.ABCICode(), "registered code of %s", want)
	codespace, gotCode, _ := errorsmod.ABCIInfo(err, false)
	require.Equal(t, types.ModuleName, codespace, "codespace of %v", err)
	require.Equal(t, code, gotCode, "code of %v", err)
}
