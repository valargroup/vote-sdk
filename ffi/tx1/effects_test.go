package tx1

import (
	"bytes"
	"testing"

	"github.com/stretchr/testify/require"
)

func testEffects() []byte {
	effects := make([]byte, EffectsLen)
	effects[0] = EffectsVersion
	return effects
}

func setTestAction(effects []byte, index int, rk, nf, cmx []byte) {
	start := 1 + index*ActionEffectsLen
	copy(effects[start+nullifierOffset:start+nullifierOffset+fieldLen], nf)
	copy(effects[start+rkOffset:start+rkOffset+fieldLen], rk)
	copy(effects[start+cmxOffset:start+cmxOffset+fieldLen], cmx)
}

func TestValidateDelegationBinding(t *testing.T) {
	rk := bytes.Repeat([]byte{1}, fieldLen)
	nf := bytes.Repeat([]byte{2}, fieldLen)
	cmx := bytes.Repeat([]byte{3}, fieldLen)

	effects := testEffects()
	setTestAction(effects, 0, rk, nf, cmx)
	require.NoError(t, ValidateDelegationBinding(effects, rk, nf, cmx))

	effects = testEffects()
	require.ErrorContains(t, ValidateDelegationBinding(effects, rk, nf, cmx), "must match")
}

func TestValidateDelegationBindingRejectsMismatchedFields(t *testing.T) {
	rk := bytes.Repeat([]byte{1}, fieldLen)
	nf := bytes.Repeat([]byte{2}, fieldLen)
	cmx := bytes.Repeat([]byte{3}, fieldLen)

	effects := testEffects()
	setTestAction(effects, 0, rk, nf, cmx)

	require.ErrorContains(t, ValidateDelegationBinding(effects, bytes.Repeat([]byte{4}, fieldLen), nf, cmx), "must match")
	require.ErrorContains(t, ValidateDelegationBinding(effects, rk, bytes.Repeat([]byte{4}, fieldLen), cmx), "must match")
	require.ErrorContains(t, ValidateDelegationBinding(effects, rk, nf, bytes.Repeat([]byte{4}, fieldLen)), "must match")
}

func TestValidateEffectsFraming(t *testing.T) {
	effects := testEffects()
	require.NoError(t, ValidateEffectsFraming(effects))
	require.ErrorContains(t, ValidateEffectsFraming(effects[:len(effects)-1]), "must be 821 bytes")

	effects[0] = ZeroOutputEffectsVersion
	require.NoError(t, ValidateEffectsFraming(effects))

	for _, version := range []byte{0, VoteEffectsVersion + 1} {
		effects[0] = version
		require.ErrorContains(t, ValidateEffectsFraming(effects), "unsupported tx1 effects version")
	}
}

func TestVoteEffectsRequireDelegationMessage(t *testing.T) {
	effects := testEffects()
	effects[0] = VoteEffectsVersion
	require.NoError(t, ValidateEffectsFraming(effects))
	digest, err := ComputeDelegationSighash(effects)
	require.ErrorContains(t, err, "require the round")
	require.Nil(t, digest)
	_, err = DelegationMessage(effects, nil, make([]byte, 32))
	require.ErrorContains(t, err, "invalid voting round")
	require.Equal(t, VoteEffectsVersion, effects[0])
}
