use voting_circuits::delegation::van_commitment_hash;
use voting_crypto_deps::pasta_curves::{group::ff::PrimeField, pallas};

/// The Go ante test verifies this same wallet submission. Its public inputs
/// hide the weight, so use the synthetic opening to check the ballot count.
#[test]
fn original_and_switched_change_commit_to_one_ballot() {
    let fixture = include_bytes!("../../x/vote/ante/testdata/switched/wallet/combined-change.bin");
    let opening: &[u8; 96] =
        include_bytes!("../../x/vote/ante/testdata/switched/wallet/combined-change.opening");

    let field = |bytes: &[u8]| pallas::Base::from_repr(bytes.try_into().unwrap()).unwrap();
    // Skip the funded note nullifier. Slots 3 and 4 hold the VAN and round ID.
    let inputs = &fixture[32..];
    let expected = van_commitment_hash(
        field(&opening[..32]),
        field(&opening[32..64]),
        pallas::Base::from(1),
        field(&inputs[128..160]),
        field(&opening[64..]),
    );
    assert_eq!(field(&inputs[96..128]), expected);
}
