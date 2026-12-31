// Package earlyclose implements the isolated, single-round upgrade rehearsal.
package earlyclose

import (
	"bytes"
	"encoding/binary"
	"fmt"

	"cosmossdk.io/core/store"
)

const Chain = "early-close-regtest-1"
const Key = "\xffregtest/early-close"
const Window = 600

// The original round record remains the input to round ID verification.
func Read(kv store.KVStore) ([]byte, uint64, error) {
	b, err := kv.Get([]byte(Key))
	if err != nil {
		return nil, 0, err
	}
	return Decode(b)
}

func Decode(b []byte) ([]byte, uint64, error) {
	if len(b) == 0 {
		return nil, 0, nil
	}
	if len(b) != 40 {
		return nil, 0, fmt.Errorf("invalid regtest deadline record of length %d", len(b))
	}
	return b[:32], binary.BigEndian.Uint64(b[32:]), nil
}

// Activate records the first upgraded block's cutoff once. A restart must
// never reset the countdown or shorten another round.
func Activate(kv store.KVStore, id []byte, now, original uint64) error {
	saved, _, err := Read(kv)
	if err != nil || saved != nil {
		return err
	}
	if len(id) != 32 || original <= now+Window {
		return fmt.Errorf("expected a long-lived active regtest round")
	}
	return kv.Set([]byte(Key), binary.BigEndian.AppendUint64(bytes.Clone(id), now+Window))
}

func End(kv store.KVStore, id []byte, original uint64) (uint64, error) {
	saved, end, err := Read(kv)
	if err != nil {
		return 0, err
	}
	if saved != nil && bytes.Equal(id, saved) {
		return min(original, end), nil
	}
	return original, nil
}
