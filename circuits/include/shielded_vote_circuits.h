/*
 * shielded_vote_circuits.h — C header for Shielded-Vote circuit verification and signature FFI.
 *
 * This header declares the C-compatible functions exported by the
 * shielded-vote-circuits Rust static library (libshielded_vote_circuits.a).
 *
 * Used by Go CGo bindings in ffi/zkp/halo2/, ffi/redpallas/, and ffi/tx1/.
 */

#ifndef SHIELDED_VOTE_CIRCUITS_H
#define SHIELDED_VOTE_CIRCUITS_H

#include <stdint.h>
#include <stddef.h>

#ifdef __cplusplus
extern "C" {
#endif

/* -----------------------------------------------------------------------
 * Thread-local error reporting
 *
 * Every FFI function stores a human-readable description of the last
 * failure in a thread-local buffer before returning a non-zero code.
 * Call sv_last_error() immediately after a failed call to retrieve it;
 * the pointer is valid until the next FFI call on the same thread.
 * ----------------------------------------------------------------------- */

/*
 * Return a pointer to the last error message for the current thread.
 *
 * The returned pointer is owned by the library; the caller MUST NOT free it.
 * It remains valid until the next FFI call on this thread overwrites the
 * buffer. Copy the string (e.g. via C.GoString() in CGo) before making
 * another FFI call.
 *
 * Returns a pointer to an empty string (never NULL) when no error is set.
 */
const char* sv_last_error(void);

/*
 * Clear the thread-local error message.
 *
 * Optional housekeeping; all FFI functions overwrite the buffer on every
 * call so an explicit clear is rarely necessary.
 */
void sv_clear_error(void);

/* -----------------------------------------------------------------------
 * Halo2 toy circuit verification
 * ----------------------------------------------------------------------- */

/*
 * Verify a toy circuit proof (constant * a^2 * b^2 = c).
 *
 * Parameters:
 *   proof_ptr        - Pointer to serialized Halo2 proof bytes.
 *   proof_len        - Length of the proof byte array.
 *   public_input_ptr - Pointer to the public input (Pallas Fp, 32-byte LE).
 *   public_input_len - Length of the public input byte array (must be 32).
 *
 * Returns:
 *    0  on successful verification.
 *   -1  if inputs are invalid (null pointers or wrong lengths).
 *   -2  if the proof does not verify.
 *   -3  if there is an internal deserialization error.
 */
int32_t sv_verify_toy_proof(
    const uint8_t* proof_ptr,
    size_t proof_len,
    const uint8_t* public_input_ptr,
    size_t public_input_len
);

/* -----------------------------------------------------------------------
 * RedPallas SpendAuth signature verification
 * ----------------------------------------------------------------------- */

/*
 * Verify a RedPallas SpendAuth signature.
 *
 * Parameters:
 *   rk_ptr      - Pointer to the 32-byte randomized verification key.
 *   rk_len      - Length of the rk byte array (must be 32).
 *   sighash_ptr - Pointer to the 32-byte sighash (message that was signed).
 *   sighash_len - Length of the sighash byte array (must be 32).
 *   sig_ptr     - Pointer to the 64-byte RedPallas signature.
 *   sig_len     - Length of the signature byte array (must be 64).
 *
 * Returns:
 *    0  on successful verification.
 *   -1  if inputs are invalid (null pointers or wrong lengths).
 *   -2  if the signature does not verify.
 *   -3  if there is a deserialization error (e.g. invalid verification key).
 */
int32_t sv_verify_redpallas_sig(
    const uint8_t* rk_ptr,
    size_t rk_len,
    const uint8_t* sighash_ptr,
    size_t sighash_len,
    const uint8_t* sig_ptr,
    size_t sig_len
);

/* -----------------------------------------------------------------------
 * Delegation TX1 signature digest
 * ----------------------------------------------------------------------- */

/*
 * Compute the canonical V6 shielded signature digest from the fixed,
 * versioned delegation TX1 effects payload.
 *
 * Parameters:
 *   effects_ptr - Pointer to the 821-byte TX1 effects payload.
 *   effects_len - Length of the payload (must be 821).
 *   out_ptr     - Pointer to a caller-owned 32-byte output buffer.
 *   out_len     - Length of the output buffer (must be 32).
 *
 * Returns:
 *    0  on success.
 *   -1  for null pointers, wrong lengths, or an unsupported version.
 *   -3  if an encoded Ironwood action or bundle field is invalid.
 *   -6  if an internal panic is caught at the FFI boundary.
 */
int32_t sv_compute_delegation_sighash(
    const uint8_t* effects_ptr,
    size_t effects_len,
    uint8_t* out_ptr,
    size_t out_len
);

/* -----------------------------------------------------------------------
 * Vote commitment tree — stateful handle (incremental per-block appends)
 * ----------------------------------------------------------------------- */

/* Opaque type for the stateful vote commitment tree handle. */
typedef struct SvTreeHandle SvTreeHandle;

/*
 * Free a tree handle previously created by sv_vote_tree_create.
 *
 * Parameters:
 *   handle - Pointer returned by sv_vote_tree_create.
 */
void sv_vote_tree_free(SvTreeHandle* handle);

/*
 * Append a batch of leaves to a stateful tree handle.
 *
 * Parameters:
 *   handle     - Pointer returned by sv_vote_tree_create_with_kv.
 *   leaves_ptr - Pointer to flat byte array of leaves (each 32 bytes LE Fp).
 *   leaf_count - Number of leaves.
 *
 * Returns:
 *    0  on success.
 *   -1  if handle is null, or leaf_count > 0 and leaves_ptr is null.
 *   -3  if a leaf contains a non-canonical field element encoding.
 *   -4  if the KV store or ShardTree returned a storage error.
 */
int32_t sv_vote_tree_append_batch(
    SvTreeHandle* handle,
    const uint8_t* leaves_ptr,
    size_t leaf_count
);

/*
 * Append count leaves starting at cursor directly from the Cosmos KV store.
 *
 * Reads each leaf from key 0x02 || (cursor+i as uint64 big-endian) via the
 * KV callbacks registered at handle creation. This is the optimised delta-
 * append path: one CGO call regardless of batch size, no Go-side allocation.
 *
 * Parameters:
 *   handle - Pointer returned by sv_vote_tree_create_with_kv.
 *   cursor - Index of the first leaf to append (current treeCursor in Go).
 *   count  - Number of leaves to append (nextIndex - treeCursor).
 *
 * Returns:
 *    0  on success.
 *   -1  if handle is null.
 *   -4  if a leaf is missing/malformed or the KV store returned an error.
 */
int32_t sv_vote_tree_append_from_kv(
    SvTreeHandle* handle,
    uint64_t cursor,
    uint64_t count
);

/*
 * Snapshot the current tree state at height (block height).
 *
 * Must be called after appending all leaves for a block so that
 * root_stateful and path_stateful queries work for that height.
 *
 * Parameters:
 *   handle - Pointer returned by sv_vote_tree_create_with_kv.
 *   height - Block height to associate with this checkpoint.
 *
 * Returns:
 *    0  on success.
 *   -1  if handle is null.
 *   -4  if the KV store returned a storage error during the checkpoint write.
 */
int32_t sv_vote_tree_checkpoint(SvTreeHandle* handle, uint32_t height);

/*
 * Return the 32-byte Merkle root at the latest checkpoint.
 *
 * Parameters:
 *   handle   - Pointer returned by sv_vote_tree_create.
 *   root_out - Pointer to a 32-byte output buffer.
 *
 * Returns:
 *    0  on success (root written to root_out).
 *   -1  if handle or root_out is null.
 */
int32_t sv_vote_tree_root_stateful(
    const SvTreeHandle* handle,
    uint8_t* root_out
);


/*
 * Return the number of leaves appended to the stateful handle so far.
 *
 * Parameters:
 *   handle - Pointer returned by sv_vote_tree_create.
 *
 * Returns 0 if handle is null.
 */
uint64_t sv_vote_tree_size(const SvTreeHandle* handle);

/*
 * Compute the Poseidon Merkle authentication path using the stateful handle.
 *
 * Parameters:
 *   handle   - Pointer returned by sv_vote_tree_create.
 *   position - Leaf index for which to generate the path.
 *   height   - Checkpoint height to use as anchor.
 *   path_out - Pointer to a 772-byte output buffer.
 *
 * Returns:
 *    0  on success (path written to path_out).
 *   -1  if handle or path_out is null.
 *   -2  if position is out of range or height has no checkpoint.
 */
int32_t sv_vote_tree_path_stateful(
    const SvTreeHandle* handle,
    uint64_t position,
    uint32_t height,
    uint8_t* path_out
);

/* -----------------------------------------------------------------------
 * Stateful vote tree — KV-backed handle creation
 * ----------------------------------------------------------------------- */

/*
 * C function pointer types for the Go KV store callbacks.
 * ctx is a stable pointer to the Go KvStoreProxy (updated each block by Go).
 *
 * get_fn:         reads a value; writes C-malloc'd buffer to *out_val / *out_val_len.
 *                 Returns 0 (found), 1 (not found), -1 (error).
 * set_fn:         writes a key-value pair. Returns 0 on success.
 * delete_fn:      deletes a key. Returns 0 on success.
 * iter_create_fn: creates an iterator over prefix; reverse=1 for descending.
 *                 Returns opaque handle or NULL on error.
 * iter_next_fn:   advances iterator; writes C-malloc'd key+val to out pointers.
 *                 Returns 0 (valid), 1 (exhausted), -1 (error).
 * iter_free_fn:   closes and frees an iterator handle.
 * free_buf_fn:    frees a C-malloc'd buffer returned by get_fn or iter_next_fn.
 */
typedef int32_t (*SvKvGetFn)(void* ctx, const uint8_t* key, size_t key_len, uint8_t** out_val, size_t* out_val_len);
typedef int32_t (*SvKvSetFn)(void* ctx, const uint8_t* key, size_t key_len, const uint8_t* val, size_t val_len);
typedef int32_t (*SvKvDeleteFn)(void* ctx, const uint8_t* key, size_t key_len);
typedef void*   (*SvKvIterCreateFn)(void* ctx, const uint8_t* prefix, size_t prefix_len, uint8_t reverse);
typedef int32_t (*SvKvIterNextFn)(void* iter, uint8_t** out_key, size_t* out_key_len, uint8_t** out_val, size_t* out_val_len);
typedef void    (*SvKvIterFreeFn)(void* iter);
typedef void    (*SvKvFreeBufFn)(uint8_t* ptr, size_t len);

/*
 * Create a KV-backed stateful tree handle.
 *
 * Shards, the cap, and checkpoints are read/written directly through the Go
 * KV callbacks. ShardTree lazily loads only the data it accesses (O(1) cold
 * start).
 *
 * next_position: CommitmentTreeState.NextIndex from KV (0 on first boot).
 * ctx:           pointer to a stable Go KvStoreProxy; updated each block.
 *
 * Returns a non-null pointer on success; free with sv_vote_tree_free.
 */
SvTreeHandle* sv_vote_tree_create_with_kv(
    void*              ctx,
    SvKvGetFn       get_fn,
    SvKvSetFn       set_fn,
    SvKvDeleteFn    delete_fn,
    SvKvIterCreateFn iter_create_fn,
    SvKvIterNextFn  iter_next_fn,
    SvKvIterFreeFn  iter_free_fn,
    SvKvFreeBufFn   free_buf_fn,
    uint64_t           next_position
);

/* -----------------------------------------------------------------------
 * Delegation circuit (ZKP #1) — real Halo2 proof verification
 * ----------------------------------------------------------------------- */

/*
 * Verify a real delegation circuit proof (ZKP #1, 15 conditions, K=12).
 *
 * The caller sends 12 x 32-byte chunks (384 bytes). The FFI decompresses
 * the compressed Pallas point and derives the nullifier domain to produce
 * the circuit's 14 Fp public inputs:
 *
 *   Slot 0:    nf_signed           -> Fp (1)
 *   Slot 1:    rk (compressed)     -> rk_x, rk_y (2)
 *   Slot 2:    cmx_new             -> Fp (1)
 *   Slot 3:    van_comm            -> Fp (1)
 *   Slot 4:    vote_round_id       -> Fp (1)
 *   Slot 5:    nc_root             -> Fp (1)
 *   Slot 6:    nf_imt_root         -> Fp (1)
 *   Slots 7-11: gov_null_1..5      -> Fp (5)
 *   (derived): dom                 -> Fp (1, from slot 4)
 *
 * Total: 12 wire chunks -> 14 circuit public inputs.
 *
 * Parameters:
 *   proof_ptr         - Pointer to serialized Halo2 proof bytes.
 *   proof_len         - Length of the proof byte array.
 *   public_inputs_ptr - Pointer to 384 bytes (12 x 32-byte chunks).
 *   public_inputs_len - Length of the public inputs byte array (must be 384).
 *
 * Returns:
 *    0  on successful verification.
 *   -1  if inputs are invalid (null pointers or wrong lengths).
 *   -2  if the proof does not verify.
 *   -3  if there is an internal deserialization error (e.g. invalid rk).
 */
int32_t sv_verify_delegation_proof(
    const uint8_t* proof_ptr,
    size_t proof_len,
    const uint8_t* public_inputs_ptr,
    size_t public_inputs_len
);

/* -----------------------------------------------------------------------
 * Delegation circuit key fingerprint
 * ----------------------------------------------------------------------- */

/*
 * Write the fingerprint of the delegation circuit verifying key that
 * sv_verify_delegation_proof verifies against.
 *
 * The fingerprint is BLAKE2b-256 (32-byte output, no key, no personalisation)
 * over the UTF-8 bytes of Rust's format!("{:?}", vk.pinned()) for that key.
 * A client built against the same delegation circuit computes the same value.
 * The first call generates the key if the verifier caches are not warm yet.
 *
 * Parameters:
 *   fingerprint_out - Pointer to 32-byte output buffer.
 *
 * Returns:
 *    0  on success (fingerprint written to fingerprint_out).
 *   -1  if fingerprint_out is null.
 *   -6  if delegation key generation fails or panics.
 */
int32_t sv_delegation_key_fingerprint(uint8_t* fingerprint_out);

/* -----------------------------------------------------------------------
 * Vote proof circuit (ZKP #2) — real Halo2 proof verification
 * ----------------------------------------------------------------------- */

/*
 * Verify a real vote proof circuit proof (ZKP #2, 11 conditions, K=11).
 *
 * The caller sends 9 x 32-byte chunks (288 bytes). The FFI decompresses
 * compressed Pallas points and converts integer slots to produce the
 * circuit's 11 Fp public inputs:
 *
 *   Slot 0: van_nullifier            -> Fp (1)
 *   Slot 1: r_vpk (compressed)       -> r_vpk_x, r_vpk_y (2)
 *   Slot 2: vote_authority_note_new  -> Fp (1)
 *   Slot 3: vote_commitment          -> Fp (1)
 *   Slot 4: vote_comm_tree_root      -> Fp (1)
 *   Slot 5: anchor_height (u64 LE)   -> Fp::from(u64) (1)
 *   Slot 6: proposal_id (u32 LE)     -> Fp::from(u32) (1)
 *   Slot 7: voting_round_id          -> Fp (1)
 *   Slot 8: ea_pk (compressed)       -> ea_pk_x, ea_pk_y (2)
 *
 * Total: 9 wire chunks -> 11 circuit public inputs.
 *
 * Parameters:
 *   proof_ptr         - Pointer to serialized Halo2 proof bytes.
 *   proof_len         - Length of the proof byte array.
 *   public_inputs_ptr - Pointer to 288 bytes (9 x 32-byte chunks).
 *   public_inputs_len - Length of the public inputs byte array (must be 288).
 *
 * Returns:
 *    0  on successful verification.
 *   -1  if inputs are invalid (null pointers or wrong lengths).
 *   -2  if the proof does not verify.
 *   -3  if there is an internal deserialization error (e.g. invalid ea_pk).
 */
int32_t sv_verify_vote_proof(
    const uint8_t* proof_ptr,
    size_t proof_len,
    const uint8_t* public_inputs_ptr,
    size_t public_inputs_len
);

/* -----------------------------------------------------------------------
 * Share Reveal circuit (ZKP #3) — real Halo2 proof verification
 * ----------------------------------------------------------------------- */

/*
 * Verify a real share reveal circuit proof (ZKP #3, 5 conditions, K=10).
 *
 * The public inputs are passed as a flat byte array of 9 x 32-byte
 * chunks (288 bytes total), in order:
 *   [share_nullifier, enc_share_c1_x, enc_share_c1_y, enc_share_c2_x,
 *    enc_share_c2_y, proposal_id, vote_decision, vote_comm_tree_root,
 *    voting_round_id]
 *
 * All values are plain Fp elements (32-byte LE canonical encoding).
 * The y-coordinates bind each commitment to the exact curve point,
 * preventing ciphertext sign-malleability.
 *
 * Parameters:
 *   proof_ptr         - Pointer to serialized Halo2 proof bytes.
 *   proof_len         - Length of the proof byte array.
 *   public_inputs_ptr - Pointer to 288 bytes (9 x 32-byte chunks).
 *   public_inputs_len - Length of the public inputs byte array (must be 288).
 *
 * Returns:
 *    0  on successful verification.
 *   -1  if inputs are invalid (null pointers or wrong lengths).
 *   -2  if the proof does not verify.
 *   -3  if there is an internal deserialization error.
 */
int32_t sv_verify_share_reveal_proof(
    const uint8_t* proof_ptr,
    size_t proof_len,
    const uint8_t* public_inputs_ptr,
    size_t public_inputs_len
);

/* -----------------------------------------------------------------------
 * Share Reveal proof generation (ZKP #3) — composite function
 * ----------------------------------------------------------------------- */

/*
 * Generate a share reveal proof (ZKP #3) in a single call.
 *
 * Performs the entire crypto pipeline: decode inputs, decompress ciphertext
 * points, derive nullifier, build circuit, generate Halo2 proof.
 *
 * Parameters:
 *   merkle_path_ptr       - Pointer to 772-byte serialized Merkle path
 *                           (from sv_vote_tree_path_stateful: 4 bytes position + 24*32 siblings).
 *   merkle_path_len       - Length (must be 772).
 *   share_comms_ptr       - Pointer to 512 bytes: 16 share commitments x 32 bytes (Fp LE).
 *   share_comms_len       - Length (must be 512).
 *   primary_blind_ptr     - Pointer to 32-byte blind factor for the revealed share (Fp LE).
 *   enc_c1_ptr            - Pointer to 32-byte compressed Pallas point (revealed share C1).
 *   enc_c2_ptr            - Pointer to 32-byte compressed Pallas point (revealed share C2).
 *   share_index           - Which of the 16 shares (0..15).
 *   proposal_id           - Proposal being voted on.
 *   vote_decision         - Vote choice.
 *   round_id_ptr          - Pointer to 32-byte round ID (canonical Pallas Fp).
 *   round_id_len          - Length (must be 32).
 *   proof_out             - Output buffer for proof bytes.
 *   proof_out_capacity    - Size of proof_out buffer (recommend 15360).
 *   proof_len_out         - On success, receives actual proof length.
 *   nullifier_out         - 32-byte output buffer for share nullifier.
 *   tree_root_out         - 32-byte output buffer for commitment tree root.
 *
 * Returns:
 *    0  on success.
 *   -1  invalid input (null pointers, wrong lengths).
 *   -3  deserialization error (non-canonical Fp or invalid curve point).
 *   -5  proof generation failure.
 */
int32_t sv_generate_share_reveal(
    const uint8_t* merkle_path_ptr,
    size_t merkle_path_len,
    const uint8_t* share_comms_ptr,
    size_t share_comms_len,
    const uint8_t* primary_blind_ptr,
    const uint8_t* enc_c1_ptr,
    const uint8_t* enc_c2_ptr,
    uint32_t share_index,
    uint32_t proposal_id,
    uint32_t vote_decision,
    const uint8_t* round_id_ptr,
    size_t round_id_len,
    uint8_t* proof_out,
    size_t proof_out_capacity,
    size_t* proof_len_out,
    uint8_t* nullifier_out,
    uint8_t* tree_root_out
);

/* -----------------------------------------------------------------------
 * Halo2 verifier cache warm-up
 * ----------------------------------------------------------------------- */

/*
 * Warm all real verifier caches used by the vote chain.
 *
 * This initializes deterministic Halo2 params and verifying keys (never
 * proving keys) for the delegation, vote commitment, and share reveal
 * circuits of both crypto suites without verifying a proof. Operators can
 * call this during readiness warm-up so the first live transaction does not
 * pay the cold-cache cost.
 *
 * Returns:
 *    0  on success.
 *   -6  if cache initialization fails or panics.
 */
int32_t sv_warm_verifier_caches(void);

/* -----------------------------------------------------------------------
 * Suite 1 (P-521 tally) verification, intake checks and helper proving
 *
 * Status codes: 0 success, -1 invalid argument, -2 proof rejected,
 * -3 decoding error, -4 relationship mismatch, -5 proof generation
 * failure, -6 internal error. Points: Pallas 32-byte compressed, P-521
 * 67-byte SEC1 compressed; a ciphertext is A || B (134 bytes).
 * ----------------------------------------------------------------------- */

/*
 * Verify a ZKP2' proof. public_inputs is 256 bytes laid out as slots 0..7
 * of sv_verify_vote_proof (ZKP2' has no ea_pk input).
 */
int32_t sv_verify_vote_proof_suite1(
    const uint8_t* proof_ptr,
    size_t proof_len,
    const uint8_t* public_inputs_ptr,
    size_t public_inputs_len
);

/*
 * Verify a ZKP3' proof. P is decoded from share_commitment (32 bytes) and
 * ct_digest is computed from the 134-byte ciphertext. tree_root and round_id
 * are 32-byte canonical Pallas Fp elements.
 */
int32_t sv_verify_share_reveal_suite1(
    const uint8_t* proof_ptr,
    size_t proof_len,
    const uint8_t* share_nullifier_ptr,
    const uint8_t* commitment_ptr,
    const uint8_t* ciphertext_ptr,
    uint32_t proposal_id,
    uint32_t vote_decision,
    const uint8_t* tree_root_ptr,
    const uint8_t* round_id_ptr
);

/*
 * Verify a 144-byte bridge proof tying P to the ciphertext under the round's
 * 67-byte ea_pk. Returns -2 if the proof or any input is rejected.
 */
int32_t sv_verify_bridge(
    const uint8_t* round_id_ptr,
    uint32_t proposal_id,
    uint32_t vote_decision,
    const uint8_t* nullifier_ptr,
    const uint8_t* commitment_ptr,
    const uint8_t* ciphertext_ptr,
    const uint8_t* round_key_ptr,
    const uint8_t* proof_ptr,
    size_t proof_len
);

/*
 * Check that Poseidon(blind, P.x, P.y, ct_digest(A, B)) equals
 * share_comms[share_index] and that the 16 commitments (512 bytes) hash to
 * shares_hash. Returns -4 on a mismatch.
 */
int32_t sv_validate_share_payload_suite1(
    const uint8_t* shares_hash_ptr,
    const uint8_t* share_comms_ptr,
    size_t share_comms_len,
    const uint8_t* primary_blind_ptr,
    const uint8_t* commitment_ptr,
    const uint8_t* ciphertext_ptr,
    uint32_t share_index
);

/*
 * Generate a ZKP3' proof for a helper reveal. Parameters mirror
 * sv_generate_share_reveal, with the revealed share given as the 32-byte
 * commitment P and the 134-byte ciphertext.
 */
int32_t sv_generate_share_reveal_suite1(
    const uint8_t* merkle_path_ptr,
    size_t merkle_path_len,
    const uint8_t* share_comms_ptr,
    size_t share_comms_len,
    const uint8_t* primary_blind_ptr,
    const uint8_t* commitment_ptr,
    const uint8_t* ciphertext_ptr,
    uint32_t share_index,
    uint32_t proposal_id,
    uint32_t vote_decision,
    const uint8_t* round_id_ptr,
    uint8_t* proof_out,
    size_t proof_out_capacity,
    size_t* proof_len_out,
    uint8_t* nullifier_out,
    uint8_t* tree_root_out
);

/* -----------------------------------------------------------------------
 * Ironwood note commitment tree root extraction
 * ----------------------------------------------------------------------- */

/*
 * Compute the Ironwood nc_root from a hex-encoded frontier string.
 *
 * The ironwoodTree field from lightwalletd's GetTreeState response is a
 * hex-encoded serialized CommitmentTree. This function hex-decodes it,
 * parses the frontier, and computes the Sinsemilla-based Merkle root.
 *
 * Parameters:
 *   hex_ptr  - Pointer to the hex-encoded Ironwood frontier string (ASCII).
 *   hex_len  - Length of the hex string (bytes/characters).
 *   root_out - Pointer to a 32-byte output buffer for the root.
 *
 * Returns:
 *    0  on success (root written to root_out).
 *   -1  if inputs are invalid (null pointers, zero length).
 *   -3  if the hex string or frontier data is invalid.
 */
int32_t sv_extract_nc_root(
    const uint8_t* hex_ptr,
    size_t hex_len,
    uint8_t* root_out
);

/* -----------------------------------------------------------------------
 * Vote commitment hash (Poseidon)
 * ----------------------------------------------------------------------- */

/*
 * Compute a vote commitment hash via Poseidon.
 *
 * VC = Poseidon(DOMAIN_VC=1, voting_round_id, shares_hash, proposal_id, vote_decision)
 *
 * Parameters:
 *   round_id_ptr    - Pointer to 32-byte canonical Pallas Fp (voting round ID).
 *   shares_hash_ptr - Pointer to 32-byte canonical Pallas Fp (shares hash).
 *   proposal_id     - Proposal index (converted to Fp internally).
 *   vote_decision   - Vote choice (converted to Fp internally).
 *   commitment_out  - Pointer to 32-byte output buffer.
 *
 * Returns:
 *    0  on success.
 *   -1  if any pointer is null.
 *   -3  if round_id or shares_hash is not a canonical Pallas Fp.
 */
int32_t sv_vote_commitment_hash(
    const uint8_t* round_id_ptr,
    const uint8_t* shares_hash_ptr,
    uint32_t proposal_id,
    uint32_t vote_decision,
    uint8_t* commitment_out
);

/*
 * Validate the caller-controlled relationships within a helper share payload.
 *
 * This checks that share_comms[share_index] commits to primary_blind and the
 * revealed ciphertext, and that shares_hash commits to all 16 share_comms.
 *
 * Returns:
 *    0  when the payload is internally consistent.
 *   -1  for null pointers, wrong lengths, or share_index > 15.
 *   -3  for non-canonical fields or invalid/identity curve points.
 *   -4  when a commitment relationship does not match.
 *   -6  if an internal panic occurred.
 */
int32_t sv_validate_share_payload(
    const uint8_t* shares_hash_ptr,
    const uint8_t* share_comms_ptr,
    size_t share_comms_len,
    const uint8_t* primary_blind_ptr,
    const uint8_t* enc_c1_ptr,
    const uint8_t* enc_c2_ptr,
    uint32_t share_index
);

/* -----------------------------------------------------------------------
 * Share nullifier hash (Poseidon)
 * ----------------------------------------------------------------------- */

/*
 * Compute a share reveal nullifier via Poseidon.
 *
 * share_nullifier = Poseidon(domain_tag_share_spend, vote_commitment, share_index, primary_blind)
 *
 * Parameters:
 *   vote_commitment_ptr - Pointer to 32-byte canonical Pallas Fp vote commitment.
 *   share_index         - Revealed share index (converted to Fp internally).
 *   primary_blind_ptr   - Pointer to 32-byte canonical Pallas Fp primary blind.
 *   nullifier_out       - Pointer to 32-byte output buffer.
 *
 * Returns:
 *    0  on success.
 *   -1  if any pointer is null.
 *   -3  if vote_commitment or primary_blind is not a canonical Pallas Fp.
 *   -6  if an internal panic occurred.
 */
int32_t sv_share_nullifier_hash(
    const uint8_t* vote_commitment_ptr,
    uint32_t share_index,
    const uint8_t* primary_blind_ptr,
    uint8_t* nullifier_out
);

/* -----------------------------------------------------------------------
 * Round ID derivation (Poseidon)
 * ----------------------------------------------------------------------- */

/*
 * Derive vote_round_id from creation height and session fields via Poseidon hash.
 *
 * Encodes the 6 inputs into 8 Fp elements and hashes with
 * Poseidon::<ConstantLength<8>> (P128Pow5T3). The output is a canonical
 * 32-byte Pallas Fp element.
 *
 * Parameters:
 *   creation_height      - Block height that created the round.
 *   snapshot_blockhash   - Pointer to 32-byte block hash.
 *   proposals_hash       - Pointer to 32-byte proposals hash.
 *   vote_end_time        - Unix timestamp when voting ends.
 *   nullifier_imt_root   - Pointer to 32-byte canonical Fp (IMT root).
 *   nc_root              - Pointer to 32-byte canonical Fp (NC root).
 *   round_id_out         - Pointer to 32-byte output buffer.
 *
 * Returns:
 *    0  on success (round_id written to round_id_out).
 *   -1  if any pointer is null.
 *   -3  if nullifier_imt_root or nc_root is not a canonical Pallas Fp.
 */
int32_t sv_derive_round_id(
    uint64_t creation_height,
    const uint8_t* snapshot_blockhash,
    const uint8_t* proposals_hash,
    uint64_t vote_end_time,
    const uint8_t* nullifier_imt_root,
    const uint8_t* nc_root,
    uint8_t* round_id_out
);

#ifdef __cplusplus
}
#endif

#endif /* SHIELDED_VOTE_CIRCUITS_H */
