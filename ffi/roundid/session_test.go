package roundid

import (
	"bytes"
	"encoding/hex"
	"testing"
)

type session struct {
	list []byte
	size uint64
}

func (session) GetSnapshotBlockhash() []byte { return bytes.Repeat([]byte{0xAA}, 32) }
func (session) GetProposalsHash() []byte     { return bytes.Repeat([]byte{0xBB}, 32) }
func (session) GetVoteEndTime() uint64       { return 2_000_000 }
func (session) GetNullifierImtRoot() []byte  { return bytes.Repeat([]byte{0x01}, 32) }
func (session) GetNcRoot() []byte            { return bytes.Repeat([]byte{0x02}, 32) }
func (s session) GetAddressListRoot() []byte { return s.list }
func (s session) GetAddressListSize() uint64 { return s.size }

func mustID(t *testing.T, chainID string, height uint64, s session) [32]byte {
	t.Helper()
	id, err := ForSession(chainID, height, s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestForSessionWithoutListKeepsTheOldID(t *testing.T) {
	s := session{}
	old, err := DeriveRoundID(1000, s.GetSnapshotBlockhash(), s.GetProposalsHash(), s.GetVoteEndTime(), s.GetNullifierImtRoot(), s.GetNcRoot())
	if err != nil {
		t.Fatal(err)
	}
	if mustID(t, "a", 1000, s) != old || mustID(t, "b", 1000, s) != old {
		t.Fatal("a round without an address list must keep its ID")
	}
}

func TestForSessionCommitsToListAndChain(t *testing.T) {
	list := session{list: bytes.Repeat([]byte{0x03}, 32)}
	other := session{list: bytes.Repeat([]byte{0x04}, 32)}
	longer := session{list: list.list, size: 1}
	ids := map[[32]byte]string{}
	for name, id := range map[string][32]byte{
		"no list":      mustID(t, "a", 1000, session{}),
		"list":         mustID(t, "a", 1000, list),
		"other list":   mustID(t, "a", 1000, other),
		"other size":   mustID(t, "a", 1000, longer),
		"other chain":  mustID(t, "b", 1000, list),
		"other height": mustID(t, "a", 1001, list),
	} {
		if clash, found := ids[id]; found {
			t.Fatalf("%q and %q have the same round ID", name, clash)
		}
		ids[id] = name
	}
	if mustID(t, "a", 1000, list) != mustID(t, "a", 1000, list) {
		t.Fatal("not deterministic")
	}
}

func TestForSessionRefusesBadInput(t *testing.T) {
	for name, list := range map[string][]byte{"short": {1}, "not canonical": bytes.Repeat([]byte{0xFF}, 32)} {
		if _, err := ForSession("a", 1000, session{list: list}); err == nil {
			t.Fatalf("%s: expected an error", name)
		}
	}
	if _, err := ForSession("", 1000, session{list: bytes.Repeat([]byte{3}, 32)}); err == nil {
		t.Fatal("expected an error for an empty chain ID")
	}
}

// Wallets derive the same ID, so a change to it would lock them out of the round.
func TestBonsaiRoundIDIsFrozen(t *testing.T) {
	id := mustID(t, "svote-test", 1000, session{list: bytes.Repeat([]byte{0x03}, 32), size: 54})
	if got := hex.EncodeToString(id[:]); got != "4c122fade378649894cb99630d855cfc8a091002189252ae05dd73111f52f000" {
		t.Fatalf("round ID %s", got)
	}
}
