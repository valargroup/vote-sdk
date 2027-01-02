# Switched delegation fixtures

All fixtures are synthetic. TX1 spends from the original receiver.

## Device signatures

Ledger Speculos and a Keystone firmware host harness signed delegations
that count only notes received at the switched key.

Each device signed three wallet cases. `receipt.bin` has a single switched
receipt, `change.bin` adds change, and `mixed.bin` also has original-key
notes that the wallet excludes.

## Combined voting weight

`wallet/combined-change.bin` comes from the software-signed
[wallet snapshot test](https://github.com/valargroup/zcash_voting/blob/aa19703973059b2da47854c845e3f713e8cee4d4/zcash_voting/src/selection/tests/switched.rs#L504-L618).
The original and switched change notes are each worth 6,250,000 zatoshis,
half the ballot minimum. The default planner selects both for one proof.

To regenerate, use the original-change then switched-change case. Create
a local round with the test's snapshot roots and use its emitted round ID
and election public key in the wallet test. Export the first note's
nullifier and the signed submission in the format below. Proofs and
signatures are randomized, so check the verified weight on each run.

`wallet/combined-change.opening` contains three 32-byte field elements
from this synthetic test only. They are the hotkey's diversified base and
transmission key x-coordinates, followed by the bundle's commitment
randomness. The Rust test uses them to check that the signed vote authority
note commits to exactly one ballot. The chain never receives this opening.

## Submission format

Each `.bin` starts with a funded test note's 32-byte nullifier for the
signature substitution check. Then come 12 public inputs of 32 bytes each
in chain order (signed nullifier, randomized key, output commitment, vote
authority note commitment, round ID, note tree root, nullifier tree root,
five governance nullifiers), TX1 effects (821 bytes), sighash (32), spend
authorization signature (64) and delegation proof. The verifier uses the
delegation key from `voting-circuits 0.17.0-rc.0`.

`make test-all-ffi` replays these submissions through the chain's validators.
It does not run the devices or repeat wallet note selection.
