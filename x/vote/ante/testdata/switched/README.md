# Switched delegation fixtures

Ledger Speculos and a Keystone firmware host harness signed these synthetic
delegations. TX1 spends from the original receiver. Only notes received at
the switched key count toward the delegation.

Each device signed three wallet cases. `receipt.bin` has a single switched
receipt, `change.bin` adds change, and `mixed.bin` also has original-key
notes that the wallet excludes.

Each file starts with the 32-byte nullifier of a funded test note used for
the signature substitution check. The remaining bytes are the public inputs
(384 bytes), TX1 effects (821), sighash (32), spend authorization signature
(64) and delegation proof. The proof uses `voting-circuits 0.17.0-rc.0`'s
delegation verifying key.

`make test-all-ffi` replays these submissions through the chain's validators.
It does not run the devices or repeat wallet note selection.
