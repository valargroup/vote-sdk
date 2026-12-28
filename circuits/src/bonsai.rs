//! Bonsai delegation proof verification, for the `zakura` backend only: Hinoki is a Zakura
//! package. The `upstream` backend refuses every proof.

#[cfg(feature = "zakura")]
use bonsai_vote_circuit::{Instance, Key, ProveError};
use voting_crypto_deps::halo2_gadgets::poseidon::primitives::{
    self as poseidon, ConstantLength, P128Pow5T3,
};
use voting_crypto_deps::pasta_curves::{group::ff::PrimeField, pallas::Base as Fp};

/// Public values of a proof, 32 bytes each.
pub const PUBLIC_CELLS: usize = 5;

const ROUND_TAG: &[u8] = b"bonsai voting round";

/// Why a Bonsai delegation proof was refused.
#[derive(Debug)]
pub enum BonsaiVerifyError {
    /// A public value is not a canonical Pallas Fp element.
    PublicInput,
    /// The proof does not decode or does not verify.
    Proof,
    /// The verifying key could not be made.
    #[cfg(feature = "zakura")]
    Key(ProveError),
    /// This build has no Hinoki verifier.
    #[cfg(not(feature = "zakura"))]
    Unsupported,
}

/// Compile the verifying key, once per process.
#[cfg(feature = "zakura")]
pub fn warm_key() -> Result<(), BonsaiVerifyError> {
    Key::cached().map(|_| ()).map_err(BonsaiVerifyError::Key)
}

/// There is no key to compile in this build.
#[cfg(not(feature = "zakura"))]
pub fn warm_key() -> Result<(), BonsaiVerifyError> {
    Ok(())
}

/// Verify a proof against `[vote_round_id, address_list_root, bonsai_nullifier, van_cmx, message tag]`.
#[cfg(feature = "zakura")]
pub fn verify(values: &[[u8; 32]; PUBLIC_CELLS], proof: &[u8]) -> Result<(), BonsaiVerifyError> {
    let instance = Instance::from_bytes(values).ok_or(BonsaiVerifyError::PublicInput)?;
    let key = Key::cached().map_err(BonsaiVerifyError::Key)?;
    if key.verify(&instance, proof) {
        Ok(())
    } else {
        Err(BonsaiVerifyError::Proof)
    }
}

/// Refuse the proof: this build cannot check it.
#[cfg(not(feature = "zakura"))]
pub fn verify(_: &[[u8; 32]; PUBLIC_CELLS], _: &[u8]) -> Result<(), BonsaiVerifyError> {
    Err(BonsaiVerifyError::Unsupported)
}

/// The ID of a round with a Bonsai address list:
/// `Poseidon("bonsai voting round", base round ID, list root, list size, chain low, chain high)`.
/// The chain values are the 128-bit halves of BLAKE2b-256 of the chain ID.
pub fn round_id(
    base_round_id: [u8; 32],
    address_list_root: [u8; 32],
    address_list_size: u64,
    chain_id: &[u8],
) -> Result<[u8; 32], &'static str> {
    let field = |bytes: [u8; 32]| Option::<Fp>::from(Fp::from_repr(bytes));
    let base = field(base_round_id).ok_or("base round ID is not a canonical Pallas Fp element")?;
    let root =
        field(address_list_root).ok_or("address_list_root is not a canonical Pallas Fp element")?;
    let mut tag = [0u8; 32];
    tag[..ROUND_TAG.len()].copy_from_slice(ROUND_TAG);
    let tag = field(tag).ok_or("the round tag is not canonical")?;
    let chain = blake2b_simd::Params::new()
        .hash_length(32)
        .personal(b"ZVoteChainID")
        .hash(chain_id);
    let [low, high] = [0, 16].map(|at| {
        let mut half = [0u8; 16];
        half.copy_from_slice(&chain.as_bytes()[at..at + 16]);
        Fp::from_u128(u128::from_le_bytes(half))
    });
    Ok(
        poseidon::Hash::<_, P128Pow5T3, ConstantLength<6>, 3, 2>::init()
            .hash([tag, base, root, Fp::from(address_list_size), low, high])
            .to_repr(),
    )
}
