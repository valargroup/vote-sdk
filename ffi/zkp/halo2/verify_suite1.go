//go:build halo2

package halo2

/*
#cgo LDFLAGS: -L${SRCDIR}/../../../circuits/target/release -lshielded_vote_circuits -ldl -lm -lpthread
#cgo darwin LDFLAGS: -framework Security -framework CoreFoundation
#include "../../../circuits/include/shielded_vote_circuits.h"
*/
import "C"

import (
	"encoding/binary"
	"fmt"
	"unsafe"

	"github.com/valargroup/vote-sdk/crypto/p521"
	"github.com/valargroup/vote-sdk/ffi/zkp"
	"github.com/valargroup/vote-sdk/x/vote/types"
)

// suite1Error maps a suite 1 FFI status code to an error labelled with what.
func suite1Error(what string, rc C.int32_t) error {
	switch rc {
	case 0:
		return nil
	case -1:
		return fmt.Errorf("%s: invalid inputs: %s", what, rustLastError())
	case -2:
		return fmt.Errorf("%s: verification failed: %s", what, rustLastError())
	case -3:
		return fmt.Errorf("%s: deserialization error: %s", what, rustLastError())
	default:
		return fmt.Errorf("%s: error code %d: %s", what, rc, rustLastError())
	}
}

// checkLen returns an error unless b is exactly n bytes.
func checkLen(name string, b []byte, n int) error {
	if len(b) != n {
		return fmt.Errorf("%s must be %d bytes, got %d", name, n, len(b))
	}
	return nil
}

// VerifyVoteProofSuite1 verifies a ZKP2' proof. The public inputs are the
// first eight slots of VerifyVoteProof's layout; inputs.EaPk is ignored.
func VerifyVoteProofSuite1(proof []byte, inputs zkp.VoteCommitmentInputs) error {
	if len(proof) == 0 || len(proof) > types.MaxProofSize {
		return fmt.Errorf("suite 1 vote proof must be 1..%d bytes, got %d", types.MaxProofSize, len(proof))
	}
	buf := make([]byte, 8*32)
	for i, field := range []struct {
		name string
		b    []byte
	}{
		{"van_nullifier", inputs.VanNullifier},
		{"r_vpk", inputs.RVpk},
		{"vote_authority_note_new", inputs.VoteAuthorityNoteNew},
		{"vote_commitment", inputs.VoteCommitment},
		{"vote_comm_tree_root", inputs.VoteCommTreeRoot},
	} {
		if err := checkLen(field.name, field.b, 32); err != nil {
			return err
		}
		copy(buf[i*32:], field.b)
	}
	binary.LittleEndian.PutUint64(buf[5*32:], inputs.AnchorHeight)
	binary.LittleEndian.PutUint32(buf[6*32:], inputs.ProposalId)
	if err := checkLen("voting_round_id", inputs.VoteRoundId, 32); err != nil {
		return err
	}
	copy(buf[7*32:], inputs.VoteRoundId)

	rc := C.sv_verify_vote_proof_suite1(
		(*C.uint8_t)(unsafe.Pointer(&proof[0])),
		C.size_t(len(proof)),
		(*C.uint8_t)(unsafe.Pointer(&buf[0])),
		C.size_t(len(buf)),
	)
	return suite1Error("suite 1 vote proof", rc)
}

// checkRevealShape checks the fixed sizes every suite 1 reveal input shares.
func checkRevealShape(inputs zkp.Suite1RevealInputs) error {
	for _, field := range []struct {
		name string
		b    []byte
		n    int
	}{
		{"share_nullifier", inputs.ShareNullifier, 32},
		{"share_commitment", inputs.ShareCommitment, 32},
		{"ciphertext", inputs.Ciphertext, p521.CiphertextSize},
		{"vote_round_id", inputs.VoteRoundId, 32},
	} {
		if err := checkLen(field.name, field.b, field.n); err != nil {
			return err
		}
	}
	return nil
}

// VerifyShareRevealProofSuite1 verifies a ZKP3' proof. The Rust side decodes
// P from the same commitment bytes the bridge sees and computes ct_digest
// from the ciphertext.
func VerifyShareRevealProofSuite1(proof []byte, inputs zkp.Suite1RevealInputs) error {
	if len(proof) == 0 || len(proof) > types.MaxProofSize {
		return fmt.Errorf("suite 1 share reveal proof must be 1..%d bytes, got %d", types.MaxProofSize, len(proof))
	}
	if err := checkRevealShape(inputs); err != nil {
		return err
	}
	if err := checkLen("vote_comm_tree_root", inputs.VoteCommTreeRoot, 32); err != nil {
		return err
	}
	rc := C.sv_verify_share_reveal_suite1(
		(*C.uint8_t)(unsafe.Pointer(&proof[0])),
		C.size_t(len(proof)),
		(*C.uint8_t)(unsafe.Pointer(&inputs.ShareNullifier[0])),
		(*C.uint8_t)(unsafe.Pointer(&inputs.ShareCommitment[0])),
		(*C.uint8_t)(unsafe.Pointer(&inputs.Ciphertext[0])),
		C.uint32_t(inputs.ProposalId),
		C.uint32_t(inputs.VoteDecision),
		(*C.uint8_t)(unsafe.Pointer(&inputs.VoteCommTreeRoot[0])),
		(*C.uint8_t)(unsafe.Pointer(&inputs.VoteRoundId[0])),
	)
	return suite1Error("suite 1 share reveal proof", rc)
}

// VerifyBridgeProof verifies a 144-byte bridge proof with the Rust verifier,
// the only production implementation.
func VerifyBridgeProof(proof []byte, inputs zkp.Suite1RevealInputs) error {
	if err := checkLen("bridge_proof", proof, types.BridgeProofSize); err != nil {
		return err
	}
	if err := checkRevealShape(inputs); err != nil {
		return err
	}
	if err := checkLen("round_key", inputs.RoundKey, p521.PointSize); err != nil {
		return err
	}
	rc := C.sv_verify_bridge(
		(*C.uint8_t)(unsafe.Pointer(&inputs.VoteRoundId[0])),
		C.uint32_t(inputs.ProposalId),
		C.uint32_t(inputs.VoteDecision),
		(*C.uint8_t)(unsafe.Pointer(&inputs.ShareNullifier[0])),
		(*C.uint8_t)(unsafe.Pointer(&inputs.ShareCommitment[0])),
		(*C.uint8_t)(unsafe.Pointer(&inputs.Ciphertext[0])),
		(*C.uint8_t)(unsafe.Pointer(&inputs.RoundKey[0])),
		(*C.uint8_t)(unsafe.Pointer(&proof[0])),
		C.size_t(len(proof)),
	)
	return suite1Error("bridge proof", rc)
}
