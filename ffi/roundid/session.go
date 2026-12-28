package roundid

/*
#include "../../circuits/include/shielded_vote_circuits.h"
*/
import "C"

import (
	"fmt"
	"unsafe"
)

// Session holds the setup fields a round ID commits to. MsgCreateVotingSession and
// VoteRound both implement it.
type Session interface {
	GetSnapshotBlockhash() []byte
	GetProposalsHash() []byte
	GetVoteEndTime() uint64
	GetNullifierImtRoot() []byte
	GetNcRoot() []byte
	GetAddressListRoot() []byte
	GetAddressListSize() uint64
}

// ForSession computes the round ID of a session created at creationHeight on chainID.
//
// Without an address list the ID is DeriveRoundID of the setup fields. With one, the ID
// also commits to the list's root and size and to the chain ID, so a Bonsai nullifier made for
// one round or chain is worth nothing on another.
func ForSession(chainID string, creationHeight uint64, session Session) ([32]byte, error) {
	base, err := DeriveRoundID(
		creationHeight,
		session.GetSnapshotBlockhash(),
		session.GetProposalsHash(),
		session.GetVoteEndTime(),
		session.GetNullifierImtRoot(),
		session.GetNcRoot(),
	)
	root := session.GetAddressListRoot()
	if err != nil || len(root) == 0 {
		return base, err
	}

	var roundID [32]byte
	if len(root) != 32 {
		return roundID, fmt.Errorf("roundid: address_list_root must be 32 bytes, got %d", len(root))
	}
	if chainID == "" {
		return roundID, fmt.Errorf("roundid: a round with an address list needs a chain ID")
	}
	chain := []byte(chainID)
	rc := C.sv_bonsai_round_id(
		(*C.uint8_t)(unsafe.Pointer(&base[0])),
		(*C.uint8_t)(unsafe.Pointer(&root[0])),
		C.uint64_t(session.GetAddressListSize()),
		(*C.uint8_t)(unsafe.Pointer(&chain[0])),
		C.size_t(len(chain)),
		(*C.uint8_t)(unsafe.Pointer(&roundID[0])),
	)
	if rc != 0 {
		return [32]byte{}, fmt.Errorf("roundid: code %d: %s", rc, C.GoString(C.sv_last_error()))
	}
	return roundID, nil
}
