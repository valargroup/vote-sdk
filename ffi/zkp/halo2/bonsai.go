//go:build halo2

package halo2

/*
#include "../../../circuits/include/shielded_vote_circuits.h"
*/
import "C"

import (
	"fmt"
	"unsafe"

	"github.com/valargroup/vote-sdk/ffi/zkp"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// VerifyBonsaiDelegationProof verifies a Bonsai delegation proof using the Rust verifier.
func VerifyBonsaiDelegationProof(proof []byte, inputs zkp.BonsaiDelegationInputs) error {
	if len(proof) == 0 || len(proof) > types.MaxBonsaiProofSize {
		return fmt.Errorf("bonsai delegation proof must be 1..%d bytes, got %d", types.MaxBonsaiProofSize, len(proof))
	}

	buf := make([]byte, 0, 5*32)
	for _, field := range []struct {
		name  string
		value []byte
	}{
		{"vote_round_id", inputs.VoteRoundId},
		{"address_list_root", inputs.AddressListRoot},
		{"bonsai_nullifier", inputs.BonsaiNullifier},
		{"van_cmx", inputs.VanCmx},
		{"message_tag", inputs.MessageTag},
	} {
		if err := validatePallasFp(field.name, field.value); err != nil {
			return fmt.Errorf("bonsai delegation: %w", err)
		}
		buf = append(buf, field.value...)
	}

	rc := C.sv_verify_bonsai_delegation_proof(
		(*C.uint8_t)(unsafe.Pointer(&proof[0])),
		C.size_t(len(proof)),
		(*C.uint8_t)(unsafe.Pointer(&buf[0])),
		C.size_t(len(buf)),
	)
	if rc != 0 {
		return fmt.Errorf("bonsai delegation proof refused with code %d: %s", rc, rustLastError())
	}
	return nil
}
