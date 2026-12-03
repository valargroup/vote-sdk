package keeper

import (
	"bytes"
	"context"
	"encoding/binary"
	"fmt"

	"cosmossdk.io/core/store"

	"github.com/valargroup/vote-sdk/x/vote/types"
)

// GetP521Key returns a validator's registered P-521 key, or nil, nil if it
// has none.
func (k Keeper) GetP521Key(kvStore store.KVStore, valoperAddr string) (*types.ValidatorP521Key, error) {
	bz, err := kvStore.Get(types.P521KeyKey(valoperAddr))
	if err != nil || bz == nil {
		return nil, err
	}
	var key types.ValidatorP521Key
	if err := unmarshal(bz, &key); err != nil {
		return nil, err
	}
	return &key, nil
}

// SetP521Key stores a validator's P-521 key and its reverse-lookup entry.
func (k Keeper) SetP521Key(kvStore store.KVStore, key *types.ValidatorP521Key) error {
	bz, err := marshal(key)
	if err != nil {
		return err
	}
	if err := kvStore.Set(types.P521KeyKey(key.ValidatorAddress), bz); err != nil {
		return err
	}
	return kvStore.Set(types.P521KeyReverseLookupKey(key.P521Pk), []byte(key.ValidatorAddress))
}

// IterateAllP521Keys visits every registered P-521 key; returning true stops.
func (k Keeper) IterateAllP521Keys(kvStore store.KVStore, cb func(key *types.ValidatorP521Key) bool) error {
	iter, err := kvStore.Iterator(types.P521KeyPrefix, types.PrefixEndBytes(types.P521KeyPrefix))
	if err != nil {
		return err
	}
	defer iter.Close()
	for ; iter.Valid(); iter.Next() {
		var key types.ValidatorP521Key
		if err := unmarshal(iter.Value(), &key); err != nil {
			return err
		}
		if cb(&key) {
			break
		}
	}
	return nil
}

// checkP521KeyUnused rejects a key another validator already registered, so
// colluding validators cannot share a deal key.
func (k Keeper) checkP521KeyUnused(kvStore store.KVStore, pk []byte) error {
	owner, err := kvStore.Get(types.P521KeyReverseLookupKey(pk))
	if err != nil {
		return err
	}
	if owner != nil {
		return fmt.Errorf("%w: already registered by %s", types.ErrDuplicateP521Key, owner)
	}
	return nil
}

// RegisterP521KeyCore stores a validator's first P-521 key. Each validator
// registers once (use RotateP521KeyCore afterwards) and each key belongs to
// one validator.
func (k Keeper) RegisterP521KeyCore(kvStore store.KVStore, valAddr string, pk []byte) error {
	existing, err := k.GetP521Key(kvStore, valAddr)
	if err != nil {
		return err
	}
	if existing != nil {
		return fmt.Errorf("%w: %s already registered a P-521 key", types.ErrDuplicateRegistration, valAddr)
	}
	if err := k.checkP521KeyUnused(kvStore, pk); err != nil {
		return err
	}
	return k.SetP521Key(kvStore, &types.ValidatorP521Key{ValidatorAddress: valAddr, P521Pk: pk})
}

// RotateP521KeyCore replaces a validator's registered P-521 key and returns
// the old one. The new key must differ and be unused.
func (k Keeper) RotateP521KeyCore(kvStore store.KVStore, valAddr string, pk []byte) ([]byte, error) {
	existing, err := k.GetP521Key(kvStore, valAddr)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return nil, fmt.Errorf("%w: %s", types.ErrNoP521Key, valAddr)
	}
	if bytes.Equal(existing.P521Pk, pk) {
		return nil, fmt.Errorf("%w: %s", types.ErrSameKey, valAddr)
	}
	if err := k.checkP521KeyUnused(kvStore, pk); err != nil {
		return nil, err
	}
	if err := kvStore.Delete(types.P521KeyReverseLookupKey(existing.P521Pk)); err != nil {
		return nil, err
	}
	if err := k.SetP521Key(kvStore, &types.ValidatorP521Key{ValidatorAddress: valAddr, P521Pk: pk}); err != nil {
		return nil, err
	}
	return existing.P521Pk, nil
}

// GetEligibleValidatorsForSuite returns the bonded, unjailed validators that
// can join a round of the given suite: those with a registered Pallas key for
// suite 0 and those with a registered P-521 key for suite 1. Suite 1 entries
// carry only p521_pk.
func (k Keeper) GetEligibleValidatorsForSuite(ctx context.Context, kvStore store.KVStore, suite uint32) ([]*types.ValidatorPallasKey, error) {
	if suite != types.CryptoSuiteP521 {
		return k.GetEligibleValidators(ctx, kvStore)
	}
	var eligible []*types.ValidatorPallasKey
	err := k.IterateAllP521Keys(kvStore, func(key *types.ValidatorP521Key) bool {
		if _, err := k.getActiveCeremonyValidator(ctx, key.ValidatorAddress); err == nil {
			eligible = append(eligible, &types.ValidatorPallasKey{
				ValidatorAddress: key.ValidatorAddress,
				P521Pk:           key.P521Pk,
			})
		}
		return false
	})
	return eligible, err
}

// GetSuite1ActivationHeight returns the height from which created rounds must
// be suite 1, or 0 if suite 1 is not active.
func (k Keeper) GetSuite1ActivationHeight(kvStore store.KVStore) (uint64, error) {
	bz, err := kvStore.Get(types.Suite1ActivationHeightKey)
	if err != nil || len(bz) != 8 {
		return 0, err
	}
	return binary.BigEndian.Uint64(bz), nil
}

// SetSuite1ActivationHeight stores the suite 1 activation height. The suite 1
// upgrade handler and genesis import are its only writers.
func (k Keeper) SetSuite1ActivationHeight(kvStore store.KVStore, height uint64) error {
	var bz [8]byte
	binary.BigEndian.PutUint64(bz[:], height)
	return kvStore.Set(types.Suite1ActivationHeightKey, bz[:])
}

// RequiredCryptoSuite returns the suite a round created at height must use:
// suite 1 at or after the activation height, suite 0 before it or when
// suite 1 is not active.
func (k Keeper) RequiredCryptoSuite(kvStore store.KVStore, height uint64) (uint32, error) {
	activation, err := k.GetSuite1ActivationHeight(kvStore)
	if err != nil {
		return 0, err
	}
	if activation != 0 && height >= activation {
		return types.CryptoSuiteP521, nil
	}
	return types.CryptoSuitePallas, nil
}
