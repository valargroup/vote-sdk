//! C FFI for suite 1 (P-521 tally) rounds: ZKP2' and ZKP3' verification, the
//! bridge verifier, the helper's intake check and helper ZKP3' proving.
//!
//! Status codes follow [`crate::ffi`]: `0` success, `-1` invalid argument,
//! `-2` proof rejected, `-3` decoding error, `-4` relationship mismatch,
//! `-5` proof generation failure, `-6` internal error. A failing call leaves
//! its reason in `sv_last_error()`.

use voting_circuits::{
    share_reveal_suite1, shares_hash_from_comms,
    suite1::{self, P521_POINT_BYTES},
    vote_proof_suite1,
};
use voting_crypto_deps::halo2_proofs::pasta::Fp;
use voting_crypto_deps::pasta_curves::{arithmetic::CurveAffine, group::ff::PrimeField};

use crate::ffi::{decode_vote_public_inputs, set_ffi_error, verify_ffi_halo2_proof};
use crate::{verifier_keys, votetree};

/// Length of a suite 1 ciphertext `A || B`.
const CIPHERTEXT_BYTES: usize = 2 * P521_POINT_BYTES;

/// Copies `N` bytes from a caller buffer.
///
/// # Safety
/// `ptr` must be valid for reads of `N` bytes.
unsafe fn read_array<const N: usize>(ptr: *const u8) -> [u8; N] {
    let mut out = [0u8; N];
    out.copy_from_slice(std::slice::from_raw_parts(ptr, N));
    out
}

/// Decodes a canonical 32-byte Pallas base field element, recording `name`
/// in the FFI error on failure.
fn decode_fp(name: &str, bytes: [u8; 32]) -> Result<Fp, i32> {
    Option::from(Fp::from_repr(bytes)).ok_or_else(|| {
        set_ffi_error(format!("{name} is not a canonical Pallas Fp element"));
        -3
    })
}

/// Decodes 16 concatenated 32-byte share commitments.
fn decode_share_comms(raw: &[u8]) -> Result<[Fp; 16], i32> {
    let mut comms = [Fp::zero(); 16];
    for (i, comm) in comms.iter_mut().enumerate() {
        let mut bytes = [0u8; 32];
        bytes.copy_from_slice(&raw[i * 32..(i + 1) * 32]);
        *comm = decode_fp("share commitment", bytes)?;
    }
    Ok(comms)
}

/// Splits `A || B` into its two 67-byte points.
fn split_ciphertext(
    ciphertext: &[u8; CIPHERTEXT_BYTES],
) -> ([u8; P521_POINT_BYTES], [u8; P521_POINT_BYTES]) {
    let mut a = [0u8; P521_POINT_BYTES];
    let mut b = [0u8; P521_POINT_BYTES];
    a.copy_from_slice(&ciphertext[..P521_POINT_BYTES]);
    b.copy_from_slice(&ciphertext[P521_POINT_BYTES..]);
    (a, b)
}

/// Runs `f`, turning a panic into status `-6` with `name` in the FFI error.
fn guarded(name: &str, f: impl FnOnce() -> i32) -> i32 {
    std::panic::catch_unwind(std::panic::AssertUnwindSafe(f)).unwrap_or_else(|_| {
        set_ffi_error(format!("{name}: internal panic"));
        -6
    })
}

/// Verify a ZKP2' proof (suite 1 vote proof).
///
/// `public_inputs` is 8 × 32 bytes with the same slot layout as slots 0 to 7
/// of `sv_verify_vote_proof`. ZKP2' has no `ea_pk` input; the chain checks
/// the cast's `ea_pk_digest` against the round instead.
///
/// # Safety
/// `proof_ptr` must be valid for `proof_len` bytes and `public_inputs_ptr`
/// for `public_inputs_len` bytes.
#[no_mangle]
pub unsafe extern "C" fn sv_verify_vote_proof_suite1(
    proof_ptr: *const u8,
    proof_len: usize,
    public_inputs_ptr: *const u8,
    public_inputs_len: usize,
) -> i32 {
    if proof_ptr.is_null() || public_inputs_ptr.is_null() || proof_len == 0 {
        return -1;
    }
    if public_inputs_len != 8 * 32 {
        return -1;
    }
    guarded("sv_verify_vote_proof_suite1", || {
        let proof = std::slice::from_raw_parts(proof_ptr, proof_len);
        let raw = std::slice::from_raw_parts(public_inputs_ptr, public_inputs_len);
        let public_inputs = match decode_vote_public_inputs(raw) {
            Ok(inputs) => inputs,
            Err(code) => return code,
        };
        let (params, vk) = match verifier_keys::vote_proof_suite1() {
            Ok(keys) => keys,
            Err(e) => {
                set_ffi_error(format!("vote_suite1: key generation failed: {e}"));
                return -6;
            }
        };
        verify_ffi_halo2_proof("vote_suite1", params, vk, proof, &public_inputs)
    })
}

/// Verify a ZKP3' proof (suite 1 share reveal).
///
/// The instance is built with `share_reveal_suite1::Instance::from_reveal`:
/// `P` is decoded from the same 32-byte `commitment` the bridge verifier
/// sees, and `ct_digest` is computed from the 134-byte `ciphertext`.
/// `tree_root` and `round_id` are 32-byte canonical Pallas base field
/// elements.
///
/// # Safety
/// Every pointer must be valid for its fixed size, and `proof_ptr` for
/// `proof_len` bytes.
#[no_mangle]
pub unsafe extern "C" fn sv_verify_share_reveal_suite1(
    proof_ptr: *const u8,
    proof_len: usize,
    share_nullifier_ptr: *const u8,
    commitment_ptr: *const u8,
    ciphertext_ptr: *const u8,
    proposal_id: u32,
    vote_decision: u32,
    tree_root_ptr: *const u8,
    round_id_ptr: *const u8,
) -> i32 {
    if proof_ptr.is_null()
        || proof_len == 0
        || share_nullifier_ptr.is_null()
        || commitment_ptr.is_null()
        || ciphertext_ptr.is_null()
        || tree_root_ptr.is_null()
        || round_id_ptr.is_null()
    {
        return -1;
    }
    guarded("sv_verify_share_reveal_suite1", || {
        let proof = std::slice::from_raw_parts(proof_ptr, proof_len);
        let decoded = (|| {
            Ok::<_, i32>((
                decode_fp("share_nullifier", read_array(share_nullifier_ptr))?,
                decode_fp("vote_comm_tree_root", read_array(tree_root_ptr))?,
                decode_fp("voting_round_id", read_array(round_id_ptr))?,
            ))
        })();
        let (share_nullifier, tree_root, round_id) = match decoded {
            Ok(values) => values,
            Err(code) => return code,
        };
        let commitment: [u8; 32] = read_array(commitment_ptr);
        let (a, b) = split_ciphertext(&read_array(ciphertext_ptr));
        let instance = match share_reveal_suite1::Instance::from_reveal(
            share_nullifier,
            &commitment,
            &a,
            &b,
            Fp::from(u64::from(proposal_id)),
            Fp::from(u64::from(vote_decision)),
            tree_root,
            round_id,
        ) {
            Some(instance) => instance,
            None => {
                set_ffi_error("share_reveal_suite1: share_commitment is not a valid Pallas point");
                return -3;
            }
        };
        let (params, vk) = match verifier_keys::share_reveal_suite1() {
            Ok(keys) => keys,
            Err(e) => {
                set_ffi_error(format!("share_reveal_suite1: key generation failed: {e}"));
                return -6;
            }
        };
        verify_ffi_halo2_proof(
            "share_reveal_suite1",
            params,
            vk,
            proof,
            &instance.to_halo2_instance(),
        )
    })
}

/// Verify a suite 1 bridge proof with
/// `voting_circuits::suite1::verify_bridge_bytes` (voting-circuits
/// `docs/suite1.md`, section 5).
///
/// `round_id` and `nullifier` are 32-byte Pallas base field encodings,
/// `commitment` is the 32-byte compressed Pallas `P`, `ciphertext` is
/// `A || B` (134 bytes) and `round_key` is the round's 67-byte `ea_pk`.
/// Returns `-2` when the proof or any input is rejected.
///
/// # Safety
/// Every pointer must be valid for its fixed size, and `proof_ptr` for
/// `proof_len` bytes.
#[no_mangle]
pub unsafe extern "C" fn sv_verify_bridge(
    round_id_ptr: *const u8,
    proposal_id: u32,
    vote_decision: u32,
    nullifier_ptr: *const u8,
    commitment_ptr: *const u8,
    ciphertext_ptr: *const u8,
    round_key_ptr: *const u8,
    proof_ptr: *const u8,
    proof_len: usize,
) -> i32 {
    if round_id_ptr.is_null()
        || nullifier_ptr.is_null()
        || commitment_ptr.is_null()
        || ciphertext_ptr.is_null()
        || round_key_ptr.is_null()
        || proof_ptr.is_null()
    {
        return -1;
    }
    guarded("sv_verify_bridge", || {
        let round_id: [u8; 32] = read_array(round_id_ptr);
        let nullifier: [u8; 32] = read_array(nullifier_ptr);
        let commitment: [u8; 32] = read_array(commitment_ptr);
        let (a, b) = split_ciphertext(&read_array(ciphertext_ptr));
        let round_key: [u8; P521_POINT_BYTES] = read_array(round_key_ptr);
        let proof = std::slice::from_raw_parts(proof_ptr, proof_len);
        match suite1::verify_bridge_bytes(
            suite1::SUITE_ID,
            &round_id,
            proposal_id,
            vote_decision,
            &nullifier,
            &commitment,
            &a,
            &b,
            &round_key,
            proof,
        ) {
            Ok(()) => 0,
            Err(e) => {
                set_ffi_error(format!("bridge: {e:?}"));
                -2
            }
        }
    })
}

/// Check a suite 1 helper share payload before it is queued: the selected
/// share's `Poseidon(blind, P.x, P.y, ct_digest(A, B))` must equal
/// `share_comms[share_index]`, and the 16 commitments must hash to
/// `shares_hash`. Returns `-4` on a mismatch and `-3` when an input does not
/// decode.
///
/// # Safety
/// `share_comms_ptr` must be valid for `share_comms_len` bytes and every other
/// pointer for its fixed size.
#[no_mangle]
pub unsafe extern "C" fn sv_validate_share_payload_suite1(
    shares_hash_ptr: *const u8,
    share_comms_ptr: *const u8,
    share_comms_len: usize,
    primary_blind_ptr: *const u8,
    commitment_ptr: *const u8,
    ciphertext_ptr: *const u8,
    share_index: u32,
) -> i32 {
    if shares_hash_ptr.is_null()
        || share_comms_ptr.is_null()
        || primary_blind_ptr.is_null()
        || commitment_ptr.is_null()
        || ciphertext_ptr.is_null()
        || share_comms_len != 16 * 32
        || share_index > 15
    {
        set_ffi_error("validate_share_payload_suite1: invalid argument");
        return -1;
    }
    guarded("sv_validate_share_payload_suite1", || {
        let decoded = (|| {
            Ok::<_, i32>((
                decode_fp("shares_hash", read_array(shares_hash_ptr))?,
                decode_share_comms(std::slice::from_raw_parts(share_comms_ptr, share_comms_len))?,
                decode_fp("primary_blind", read_array(primary_blind_ptr))?,
            ))
        })();
        let (shares_hash, share_comms, blind) = match decoded {
            Ok(values) => values,
            Err(code) => return code,
        };
        let commitment: [u8; 32] = read_array(commitment_ptr);
        let p = match suite1::decode_pallas_point(&commitment) {
            Some(p) => p,
            None => {
                set_ffi_error(
                    "validate_share_payload_suite1: commitment is not a valid Pallas point",
                );
                return -3;
            }
        };
        let p = p
            .coordinates()
            .expect("decoded points are not the identity");
        let (a, b) = split_ciphertext(&read_array(ciphertext_ptr));
        let digest = suite1::ct_digest_field(&suite1::ct_digest(&a, &b));
        if vote_proof_suite1::share_commitment(blind, *p.x(), *p.y(), digest)
            != share_comms[share_index as usize]
        {
            set_ffi_error("validate_share_payload_suite1: selected share commitment mismatch");
            return -4;
        }
        if shares_hash_from_comms(share_comms) != shares_hash {
            set_ffi_error("validate_share_payload_suite1: shares hash mismatch");
            return -4;
        }
        0
    })
}

/// Generate a ZKP3' proof for a helper reveal.
///
/// Mirrors `sv_generate_share_reveal`, with the revealed share given as the
/// 32-byte commitment `P` and the 134-byte ciphertext `A || B`. On success it
/// writes the proof, the share nullifier and the tree root it opened.
///
/// # Safety
/// Every pointer must be valid for its length or fixed size, and
/// `proof_out` for `proof_out_capacity` bytes.
#[no_mangle]
pub unsafe extern "C" fn sv_generate_share_reveal_suite1(
    merkle_path_ptr: *const u8,
    merkle_path_len: usize,
    share_comms_ptr: *const u8,
    share_comms_len: usize,
    primary_blind_ptr: *const u8,
    commitment_ptr: *const u8,
    ciphertext_ptr: *const u8,
    share_index: u32,
    proposal_id: u32,
    vote_decision: u32,
    round_id_ptr: *const u8,
    proof_out: *mut u8,
    proof_out_capacity: usize,
    proof_len_out: *mut usize,
    nullifier_out: *mut u8,
    tree_root_out: *mut u8,
) -> i32 {
    if merkle_path_ptr.is_null()
        || share_comms_ptr.is_null()
        || primary_blind_ptr.is_null()
        || commitment_ptr.is_null()
        || ciphertext_ptr.is_null()
        || round_id_ptr.is_null()
        || proof_out.is_null()
        || proof_len_out.is_null()
        || nullifier_out.is_null()
        || tree_root_out.is_null()
        || merkle_path_len != votetree::MERKLE_PATH_BYTES
        || share_comms_len != 16 * 32
        || share_index > 15
    {
        return -1;
    }
    guarded("sv_generate_share_reveal_suite1", || {
        let merkle_path = std::slice::from_raw_parts(merkle_path_ptr, merkle_path_len);
        let position = u32::from_le_bytes(merkle_path[..4].try_into().unwrap());
        let mut auth_path = [Fp::zero(); voting_circuits::VOTE_COMM_TREE_DEPTH];
        let decoded = (|| {
            for (i, node) in auth_path.iter_mut().enumerate() {
                let mut bytes = [0u8; 32];
                bytes.copy_from_slice(&merkle_path[4 + i * 32..4 + (i + 1) * 32]);
                *node = decode_fp("merkle path node", bytes)?;
            }
            Ok::<_, i32>((
                decode_share_comms(std::slice::from_raw_parts(share_comms_ptr, share_comms_len))?,
                decode_fp("primary_blind", read_array(primary_blind_ptr))?,
                decode_fp("voting_round_id", read_array(round_id_ptr))?,
            ))
        })();
        let (share_comms, blind, round_id) = match decoded {
            Ok(values) => values,
            Err(code) => return code,
        };
        let commitment: [u8; 32] = read_array(commitment_ptr);
        let (a, b) = split_ciphertext(&read_array(ciphertext_ptr));
        let bundle = match share_reveal_suite1::build_share_reveal(
            auth_path,
            position,
            share_comms,
            blind,
            &commitment,
            &a,
            &b,
            share_index,
            Fp::from(u64::from(proposal_id)),
            Fp::from(u64::from(vote_decision)),
            round_id,
        ) {
            Some(bundle) => bundle,
            None => {
                set_ffi_error("share_reveal_suite1_gen: commitment is not a valid Pallas point");
                return -3;
            }
        };
        let proof = match share_reveal_suite1::create_share_reveal_proof(
            bundle.circuit,
            &bundle.instance,
        ) {
            Ok(proof) => proof,
            Err(e) => {
                set_ffi_error(format!(
                    "share_reveal_suite1_gen: proof generation failed: {e:?}"
                ));
                return -5;
            }
        };
        if proof.len() > proof_out_capacity {
            set_ffi_error("share_reveal_suite1_gen: proof buffer too small");
            return -5;
        }
        std::ptr::copy_nonoverlapping(proof.as_ptr(), proof_out, proof.len());
        *proof_len_out = proof.len();
        let nullifier = bundle.instance.share_nullifier.to_repr();
        std::ptr::copy_nonoverlapping(nullifier.as_ptr(), nullifier_out, 32);
        let root = bundle.instance.vote_comm_tree_root.to_repr();
        std::ptr::copy_nonoverlapping(root.as_ptr(), tree_root_out, 32);
        0
    })
}
