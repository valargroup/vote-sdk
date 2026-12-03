//! Verifier-only Halo2 keys for every circuit the chain verifies.
//!
//! Validators verify proofs but never make them, so these caches keep only the
//! params and verifying key and skip proving-key generation. Each key equals
//! the one in the circuit's own prover cache: both come from `keygen_vk` over
//! `Params::new(K)` and `Circuit::default()`.

use std::sync::OnceLock;

use voting_crypto_deps::halo2_proofs::{
    pasta::{EqAffine, Fp},
    plonk::{self, keygen_vk, VerifyingKey},
    poly::commitment::Params,
};

/// Params and verifying key for one circuit.
pub(crate) type VerifierKeys = (Params<EqAffine>, VerifyingKey<EqAffine>);

type Cache = OnceLock<Result<VerifierKeys, String>>;

static DELEGATION: Cache = OnceLock::new();
static VOTE_PROOF: Cache = OnceLock::new();
static SHARE_REVEAL: Cache = OnceLock::new();
static VOTE_PROOF_SUITE1: Cache = OnceLock::new();
static SHARE_REVEAL_SUITE1: Cache = OnceLock::new();

/// Returns the cached keys, generating them on first use. A keygen failure is
/// cached too, so every later call reports the same error.
fn cached<C: plonk::Circuit<Fp> + Default>(
    cache: &'static Cache,
    k: u32,
) -> Result<&'static VerifierKeys, String> {
    cache
        .get_or_init(|| {
            let params = Params::new(k);
            keygen_vk(&params, &C::default())
                .map(|vk| (params, vk))
                .map_err(|e| format!("{e:?}"))
        })
        .as_ref()
        .map_err(Clone::clone)
}

/// Delegation (ZKP 1) verifier keys.
pub(crate) fn delegation() -> Result<&'static VerifierKeys, String> {
    use voting_circuits::delegation::{Circuit, K};
    cached::<Circuit>(&DELEGATION, K)
}

/// Suite 0 vote proof (ZKP 2) verifier keys.
pub(crate) fn vote_proof() -> Result<&'static VerifierKeys, String> {
    use voting_circuits::vote_proof::{Circuit, K};
    cached::<Circuit>(&VOTE_PROOF, K)
}

/// Suite 0 share reveal (ZKP 3) verifier keys.
pub(crate) fn share_reveal() -> Result<&'static VerifierKeys, String> {
    use voting_circuits::share_reveal::{Circuit, K};
    cached::<Circuit>(&SHARE_REVEAL, K)
}

/// Suite 1 vote proof (ZKP2') verifier keys.
pub(crate) fn vote_proof_suite1() -> Result<&'static VerifierKeys, String> {
    use voting_circuits::vote_proof_suite1::{Circuit, K};
    cached::<Circuit>(&VOTE_PROOF_SUITE1, K)
}

/// Suite 1 share reveal (ZKP3') verifier keys.
pub(crate) fn share_reveal_suite1() -> Result<&'static VerifierKeys, String> {
    use voting_circuits::share_reveal_suite1::{Circuit, K};
    cached::<Circuit>(&SHARE_REVEAL_SUITE1, K)
}

/// Generates every circuit's verifier keys, one thread per circuit, so warm-up
/// takes as long as the slowest keygen.
pub(crate) fn warm_all() -> Result<(), String> {
    let handles: [(&str, std::thread::JoinHandle<Result<(), String>>); 5] = [
        ("delegation", std::thread::spawn(|| delegation().map(drop))),
        ("vote", std::thread::spawn(|| vote_proof().map(drop))),
        (
            "share_reveal",
            std::thread::spawn(|| share_reveal().map(drop)),
        ),
        (
            "vote_suite1",
            std::thread::spawn(|| vote_proof_suite1().map(drop)),
        ),
        (
            "share_reveal_suite1",
            std::thread::spawn(|| share_reveal_suite1().map(drop)),
        ),
    ];
    for (name, handle) in handles {
        match handle.join() {
            Ok(Ok(())) => {}
            Ok(Err(e)) => return Err(format!("{name} cache warm-up failed: {e}")),
            Err(_) => return Err(format!("{name} cache warm-up panicked")),
        }
    }
    Ok(())
}
