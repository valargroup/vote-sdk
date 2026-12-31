// Package tx1 validates delegation transaction effects and computes their
// canonical Ironwood signature digest.
package tx1

import (
	"bytes"
	"fmt"
)

const (
	// EffectsVersion identifies the current fixed V6/NU6.3 delegation
	// transaction profile, which pays the voting hotkey 1 zatoshi.
	EffectsVersion byte = 2
	// ZeroOutputEffectsVersion identifies the earlier profile, which pays the
	// voting hotkey 0 zatoshi. See circuits/src/tx1.rs for both.
	ZeroOutputEffectsVersion byte = 1
	// ActionCount is the number of Ironwood actions in the delegation transaction.
	ActionCount = 1
	// ActionEffectsLen is the serialized length of one Ironwood action's effecting data.
	ActionEffectsLen = 820
	// EffectsLen is the serialized length of the versioned delegation effects payload.
	EffectsLen = 1 + ActionCount*ActionEffectsLen

	fieldLen        = 32
	nullifierOffset = 32
	rkOffset        = 64
	cmxOffset       = 96
)

// ValidateEffectsFraming checks the version and fixed length of a delegation
// transaction effects payload.
func ValidateEffectsFraming(effects []byte) error {
	if len(effects) != EffectsLen {
		return fmt.Errorf("tx1 effects must be %d bytes, got %d", EffectsLen, len(effects))
	}
	if effects[0] != VoteEffectsVersion && effects[0] != EffectsVersion && effects[0] != ZeroOutputEffectsVersion {
		return fmt.Errorf("unsupported tx1 effects version: expected %d, %d or %d, got %d", VoteEffectsVersion, EffectsVersion, ZeroOutputEffectsVersion, effects[0])
	}
	return nil
}

// ValidateDelegationBinding requires the action's randomized key, nullifier,
// and commitment to match the delegation message.
func ValidateDelegationBinding(effects, rk, signedNoteNullifier, cmxNew []byte) error {
	if err := ValidateEffectsFraming(effects); err != nil {
		return err
	}
	fields := []struct {
		name  string
		value []byte
	}{
		{name: "rk", value: rk},
		{name: "signed_note_nullifier", value: signedNoteNullifier},
		{name: "cmx_new", value: cmxNew},
	}
	for _, field := range fields {
		if len(field.value) != fieldLen {
			return fmt.Errorf("%s must be %d bytes, got %d", field.name, fieldLen, len(field.value))
		}
	}

	start := 1
	if !bytes.Equal(effects[start+rkOffset:start+rkOffset+fieldLen], rk) ||
		!bytes.Equal(effects[start+nullifierOffset:start+nullifierOffset+fieldLen], signedNoteNullifier) ||
		!bytes.Equal(effects[start+cmxOffset:start+cmxOffset+fieldLen], cmxNew) {
		return fmt.Errorf("tx1 action must match delegation rk, signed_note_nullifier, and cmx_new")
	}
	return nil
}

// VoteEffectsVersion uses version two effects with a vote-only authorization.
const VoteEffectsVersion byte = 3

// validateDigestEffects reserves version three for DelegationMessage. A raw
// digest alone cannot represent a voting authorization in either build.
func validateDigestEffects(effects []byte) error {
	if err := ValidateEffectsFraming(effects); err != nil {
		return err
	}
	if effects[0] == VoteEffectsVersion {
		return fmt.Errorf("vote-only effects require the round and authority commitment")
	}
	return nil
}

// DelegationMessage selects exactly one signature domain. The device and
// validator both construct the 112-byte message, never a payment digest alone.
func DelegationMessage(effects, round, authority []byte) ([]byte, error) {
	if err := ValidateEffectsFraming(effects); err != nil {
		return nil, err
	}
	if effects[0] != VoteEffectsVersion {
		return ComputeDelegationSighash(effects)
	}
	if len(round) != 32 || len(authority) != 32 {
		return nil, fmt.Errorf("invalid voting round or authority length")
	}
	canonical := bytes.Clone(effects)
	canonical[0] = EffectsVersion
	digest, err := ComputeDelegationSighash(canonical)
	if err != nil {
		return nil, err
	}
	msg := append([]byte("ZcashVoteAuthV1!"), round...)
	msg = append(msg, authority...)
	return append(msg, digest...), nil
}
