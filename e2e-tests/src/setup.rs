//! Build a real delegation bundle for E2E tests (ZKP #1 + RedPallas).
//!
//! Prepares session parameters and delegation witnesses, then binds each proof
//! and RedPallas signature to the round ID emitted by the chain.

use crate::payloads::{DelegationBundlePayload, SetupRoundFields};
use base64::{engine::general_purpose::STANDARD as BASE64_STANDARD, Engine as _};
use ff::{Field, PrimeField};
use group::GroupEncoding;
use incrementalmerkletree::{Hashable, Level};
use orchard::{
    keys::{FullViewingKey, Scope, SpendAuthorizingKey, SpendingKey},
    note::{ExtractedNoteCommitment, Note, NoteVersion, Rho},
    tree::{MerkleHashOrchard, MerklePath},
    value::NoteValue,
    NOTE_COMMITMENT_TREE_DEPTH,
};
use pasta_curves::arithmetic::CurveAffine;
use pasta_curves::pallas;
use serde::Deserialize;
use voting_circuits::delegation::{
    build_delegation_bundle, create_delegation_proof, verify_delegation_proof, ImtProofData,
    ImtProvider, RealNoteInput, SpacedLeafImtProvider,
};
use voting_circuits::rand::rngs::OsRng;
use zcash_voting::VotingHotkey;

/// Far-future vote_end_time (Jan 1 2100 UTC) for long-running E2E tests.
/// The emitted round ID still includes the chain's actual creation height.
const FAR_FUTURE_VOTE_END_TIME: u64 = 4102444800;

#[derive(Deserialize)]
struct DelegationTX1Fixture {
    tx1_effects: String,
}

fn delegation_tx1_effects(
    rk: &[u8; 32],
    signed_note_nullifier: &[u8; 32],
    cmx_new: &[u8; 32],
) -> Result<Vec<u8>, Box<dyn std::error::Error + Send + Sync>> {
    let fixture: DelegationTX1Fixture = serde_json::from_str(include_str!(
        "../../testutil/testdata/delegation_tx1_effects_v1.json"
    ))?;
    let mut effects = BASE64_STANDARD.decode(fixture.tx1_effects)?;
    if effects.len() != shielded_vote_circuits::tx1::EFFECTS_LEN
        || effects[0] != shielded_vote_circuits::tx1::EFFECTS_VERSION
    {
        return Err("invalid delegation TX1 fixture framing".into());
    }

    const ACTION_START: usize = 1;
    effects[ACTION_START + 32..ACTION_START + 64].copy_from_slice(signed_note_nullifier);
    effects[ACTION_START + 64..ACTION_START + 96].copy_from_slice(rk);
    effects[ACTION_START + 96..ACTION_START + 128].copy_from_slice(cmx_new);
    Ok(effects)
}

/// Data from delegation that the vote proof builder needs.
pub struct VoteProofDelegationData {
    /// The spending key used for fixture generation.
    pub sk: SpendingKey,
    /// Blinding factor for the VAN (van_comm).
    pub van_comm_rand: pallas::Base,
    /// Vote round identifier as a Pallas field element.
    pub vote_round_id: pallas::Base,
    /// Sum of delegated note values.
    pub total_note_value: u64,
    /// The VAN leaf value (van_comm) appended to the commitment tree.
    pub van_comm: pallas::Base,
    /// The cmx_new output note commitment from delegation (not appended to VCT).
    pub cmx_new: pallas::Base,
}

/// Prepared delegation witness data that can be bound to the on-chain round ID.
pub struct PreparedDelegationBundle {
    sk: SpendingKey,
    fvk: FullViewingKey,
    alpha: pallas::Scalar,
    van_comm_rand: pallas::Base,
    output_recipient: orchard::Address,
    note_inputs: Vec<RealNoteInput>,
    nc_root: pallas::Base,
    total_note_value: u64,
}

impl PreparedDelegationBundle {
    /// The real notes this delegation spends, as zcash_voting's bundle rows
    /// record them (`insert_bundle_notes`). The fixture has no UFVK string,
    /// so `ufvk_str` is empty; the SDK only hashes it into the note identity.
    pub fn voting_db_notes(&self) -> Vec<zcash_voting::NoteInfo> {
        self.note_inputs
            .iter()
            .map(|input| zcash_voting::NoteInfo {
                commitment: ExtractedNoteCommitment::from(input.note.commitment())
                    .to_bytes()
                    .to_vec(),
                nullifier: input.note.nullifier(&input.fvk).to_bytes().to_vec(),
                value: input.note.value().inner(),
                position: u64::from(input.merkle_path.position()),
                diversifier: input.note.recipient().diversifier().as_array().to_vec(),
                rho: input.note.rho().to_bytes().to_vec(),
                rseed: input.note.rseed().as_bytes().to_vec(),
                scope: match input.scope {
                    Scope::External => 0,
                    Scope::Internal => 1,
                },
                ufvk_str: String::new(),
                // The fixture's notes are received at the bundle key itself.
                receiving_rivk: None,
            })
            .collect()
    }

    /// The spend authorization randomizer `alpha`, in its canonical encoding.
    pub fn alpha_repr(&self) -> [u8; 32] {
        self.alpha.to_repr()
    }

    /// Build ZKP #1 and its payload using the round ID emitted by the create tx.
    pub fn build_for_round_id(
        self,
        round_id: &[u8],
    ) -> Result<
        (DelegationBundlePayload, VoteProofDelegationData),
        Box<dyn std::error::Error + Send + Sync>,
    > {
        let vote_round_id = vote_round_id_from_bytes(round_id)?;
        build_delegation_payload(
            self.note_inputs,
            self.fvk,
            self.sk,
            self.alpha,
            self.output_recipient,
            vote_round_id,
            self.nc_root,
            self.van_comm_rand,
            self.total_note_value,
        )
    }
}

fn vote_round_id_from_bytes(
    round_id: &[u8],
) -> Result<pallas::Base, Box<dyn std::error::Error + Send + Sync>> {
    let bytes: [u8; 32] = round_id
        .try_into()
        .map_err(|_| format!("vote_round_id must be 32 bytes, got {}", round_id.len()))?;
    Option::from(pallas::Base::from_repr(bytes))
        .ok_or_else(|| "vote_round_id must be a canonical Pallas Fp element".into())
}

fn build_delegation_payload(
    note_inputs: Vec<RealNoteInput>,
    fvk: FullViewingKey,
    sk: SpendingKey,
    alpha: pallas::Scalar,
    output_recipient: orchard::Address,
    vote_round_id: pallas::Base,
    nc_root: pallas::Base,
    van_comm_rand: pallas::Base,
    total_note_value: u64,
) -> Result<
    (DelegationBundlePayload, VoteProofDelegationData),
    Box<dyn std::error::Error + Send + Sync>,
> {
    let mut rng = OsRng;
    let imt = SpacedLeafImtProvider::new();

    let bundle = build_delegation_bundle(
        note_inputs,
        &fvk,
        alpha,
        output_recipient,
        vote_round_id,
        nc_root,
        van_comm_rand,
        &imt,
        &mut rng,
        None,
    )
    .map_err(|e| format!("build_delegation_bundle: {}", e))?;

    let proof = create_delegation_proof(bundle.circuit, &bundle.instance)
        .map_err(|e| format!("create_delegation_proof: {:?}", e))?;
    verify_delegation_proof(&proof, &bundle.instance)
        .map_err(|e| format!("verify_delegation_proof: {}", e))?;

    let ask = SpendAuthorizingKey::from(&sk);
    let rsk = ask.randomize(&alpha);

    let rk_bytes = rk_bytes_from_instance(&bundle.instance);
    let nf_signed_bytes = bundle.instance.nf_signed.to_bytes();
    let cmx_new_bytes = bundle.instance.cmx_new.to_repr();
    let van_cmx_bytes = bundle.instance.van_comm.to_repr();
    let gov_null_bytes: Vec<[u8; 32]> = bundle
        .instance
        .gov_null
        .iter()
        .map(|g| g.to_repr())
        .collect();
    let tx1_effects = delegation_tx1_effects(&rk_bytes, &nf_signed_bytes, &cmx_new_bytes)?;
    let sighash = shielded_vote_circuits::tx1::sighash(&tx1_effects)
        .map_err(|e| format!("delegation TX1 sighash: {e}"))?;
    let sig = rsk.sign(&mut rng, &sighash);

    let sig_bytes: [u8; 64] = (&sig).into();

    let payload = DelegationBundlePayload {
        rk: rk_bytes.to_vec(),
        spend_auth_sig: sig_bytes.to_vec(),
        tx1_effects,
        signed_note_nullifier: nf_signed_bytes.to_vec(),
        cmx_new: cmx_new_bytes[..].to_vec(),
        van_cmx: van_cmx_bytes[..].to_vec(),
        gov_nullifiers: gov_null_bytes.iter().map(|b| b.to_vec()).collect(),
        proof,
    };

    let vote_proof_data = VoteProofDelegationData {
        sk,
        van_comm_rand,
        vote_round_id,
        total_note_value,
        van_comm: bundle.instance.van_comm,
        cmx_new: bundle.instance.cmx_new,
    };

    Ok((payload, vote_proof_data))
}

fn rk_bytes_from_instance(instance: &voting_circuits::delegation::Instance) -> [u8; 32] {
    let rk_affine =
        Option::<pallas::Affine>::from(pallas::Affine::from_xy(instance.rk_x, instance.rk_y))
            .expect("delegation instance rk coordinates must be on-curve");
    rk_affine.to_bytes().into()
}

/// Prepare delegation inputs and session fields for the E2E test.
/// The returned witness data must be bound to the actual round ID emitted by
/// MsgCreateVotingSession before submitting MsgDelegateVote.
///
/// `vote_end_time_override`: if None, uses FAR_FUTURE_VOTE_END_TIME. Pass
/// `Some(now + secs)` when the test needs the round to transition to TALLYING
/// within a specific window.
///
/// If `sk_override` is Some, uses that SpendingKey (e.g. derived from a hotkey seed
/// via ZIP-32, for testing the zcash_voting path). Otherwise generates a random key.
pub fn prepare_delegation_bundle_for_test(
    sk_override: Option<SpendingKey>,
    vote_end_time_override: Option<u64>,
) -> Result<(PreparedDelegationBundle, SetupRoundFields), Box<dyn std::error::Error + Send + Sync>>
{
    prepare_delegation_bundle_with_recipient(sk_override, None, vote_end_time_override)
}

/// Prepare a delegation whose output belongs to the typed voting hotkey.
pub fn prepare_delegation_bundle_for_hotkey(
    voting_hotkey: &VotingHotkey,
    vote_end_time_override: Option<u64>,
) -> Result<(PreparedDelegationBundle, SetupRoundFields), Box<dyn std::error::Error + Send + Sync>>
{
    let output_recipient = Option::<orchard::Address>::from(
        orchard::Address::from_raw_address_bytes(voting_hotkey.raw_orchard_address()),
    )
    .ok_or("invalid voting hotkey address")?;
    prepare_delegation_bundle_with_recipient(None, Some(output_recipient), vote_end_time_override)
}

fn prepare_delegation_bundle_with_recipient(
    sk_override: Option<SpendingKey>,
    output_recipient_override: Option<orchard::Address>,
    vote_end_time_override: Option<u64>,
) -> Result<(PreparedDelegationBundle, SetupRoundFields), Box<dyn std::error::Error + Send + Sync>>
{
    let mut rng = OsRng;

    let sk = sk_override.unwrap_or_else(|| SpendingKey::random(&mut rng));
    let fvk: FullViewingKey = (&sk).into();
    let output_recipient =
        output_recipient_override.unwrap_or_else(|| fvk.address_at(1u32, Scope::External));
    let alpha = pallas::Scalar::random(&mut rng);
    let van_comm_rand = pallas::Base::random(&mut rng);

    // Two notes with mixed scopes to exercise both External and Internal paths.
    let note_value_ext = 8_000_000u64;
    let note_value_int = 7_000_000u64;
    let total_note_value = note_value_ext + note_value_int;

    let recipient_ext = fvk.address_at(0u32, Scope::External);
    let recipient_int = fvk.address_at(0u32, Scope::Internal);

    let (_, _, dummy_parent) = Note::dummy(&mut rng, None, NoteVersion::V3);
    let note_ext = Note::new(
        recipient_ext,
        NoteValue::from_raw(note_value_ext),
        Rho::from_nf_old(dummy_parent.nullifier(&fvk)),
        NoteVersion::V3,
        &mut rng,
    );
    let (_, _, dummy_parent2) = Note::dummy(&mut rng, None, NoteVersion::V3);
    let note_int = Note::new(
        recipient_int,
        NoteValue::from_raw(note_value_int),
        Rho::from_nf_old(dummy_parent2.nullifier(&fvk)),
        NoteVersion::V3,
        &mut rng,
    );

    let empty_leaf = MerkleHashOrchard::empty_leaf();
    let cmx_ext = ExtractedNoteCommitment::from(note_ext.commitment());
    let cmx_int = ExtractedNoteCommitment::from(note_int.commitment());
    let leaves = [
        MerkleHashOrchard::from_cmx(&cmx_ext),
        MerkleHashOrchard::from_cmx(&cmx_int),
        empty_leaf,
        empty_leaf,
    ];
    let l1_0 = MerkleHashOrchard::combine(Level::from(0), &leaves[0], &leaves[1]);
    let l1_1 = MerkleHashOrchard::combine(Level::from(0), &leaves[2], &leaves[3]);
    let l2_0 = MerkleHashOrchard::combine(Level::from(1), &l1_0, &l1_1);
    let mut current = l2_0;
    for level in 2..NOTE_COMMITMENT_TREE_DEPTH {
        let sibling = MerkleHashOrchard::empty_root(Level::from(level as u8));
        current = MerkleHashOrchard::combine(Level::from(level as u8), &current, &sibling);
    }
    let nc_root_bytes = current.to_bytes();
    let nc_root: pallas::Base = pallas::Base::from_repr(nc_root_bytes).unwrap();

    let imt = SpacedLeafImtProvider::new();
    let nf_imt_root = imt.root();

    // Note 0 (External) at position 0: sibling is leaves[1], parent sibling is l1_1
    let mut auth_path_0 = [MerkleHashOrchard::empty_leaf(); NOTE_COMMITMENT_TREE_DEPTH];
    auth_path_0[0] = leaves[1];
    auth_path_0[1] = l1_1;
    for level in 2..NOTE_COMMITMENT_TREE_DEPTH {
        auth_path_0[level] = MerkleHashOrchard::empty_root(Level::from(level as u8));
    }
    let merkle_path_0 = MerklePath::from_parts(0u32, auth_path_0);

    let nf_ext = note_ext.nullifier(&fvk);
    let nf_ext_fp: pallas::Base = pallas::Base::from_repr(nf_ext.to_bytes()).unwrap();
    let imt_proof_0 = imt.non_membership_proof(nf_ext_fp)?;

    // Note 1 (Internal) at position 1: sibling is leaves[0], parent sibling is l1_1
    let mut auth_path_1 = [MerkleHashOrchard::empty_leaf(); NOTE_COMMITMENT_TREE_DEPTH];
    auth_path_1[0] = leaves[0];
    auth_path_1[1] = l1_1;
    for level in 2..NOTE_COMMITMENT_TREE_DEPTH {
        auth_path_1[level] = MerkleHashOrchard::empty_root(Level::from(level as u8));
    }
    let merkle_path_1 = MerklePath::from_parts(1u32, auth_path_1);

    let nf_int = note_int.nullifier(&fvk);
    let nf_int_fp: pallas::Base = pallas::Base::from_repr(nf_int.to_bytes()).unwrap();
    let imt_proof_1 = imt.non_membership_proof(nf_int_fp)?;

    let note_inputs = vec![
        RealNoteInput {
            note: note_ext,
            fvk: fvk.clone(),
            merkle_path: merkle_path_0,
            imt_proof: imt_proof_0,
            scope: Scope::External,
        },
        RealNoteInput {
            note: note_int,
            fvk: fvk.clone(),
            merkle_path: merkle_path_1,
            imt_proof: imt_proof_1,
            scope: Scope::Internal,
        },
    ];

    let snapshot_blockhash = [0xAAu8; 32];
    let proposals_hash = [0xBBu8; 32];

    let nc_root_repr = nc_root.to_repr();
    let nf_imt_root_repr = nf_imt_root.to_repr();

    let snapshot_height: u64 = 42_000;
    let round_id_fields = SetupRoundFields {
        snapshot_height,
        snapshot_blockhash,
        proposals_hash,
        vote_end_time: vote_end_time_override.unwrap_or(FAR_FUTURE_VOTE_END_TIME),
        nullifier_imt_root: nf_imt_root_repr,
        nc_root: nc_root_repr,
    };
    let prepared = PreparedDelegationBundle {
        sk,
        fvk,
        alpha,
        van_comm_rand,
        output_recipient,
        note_inputs,
        nc_root,
        total_note_value,
    };

    Ok((prepared, round_id_fields))
}

/// Build delegation bundle and session fields using the legacy precomputed ID.
/// Live-chain tests should prefer `prepare_delegation_bundle_for_test` so the
/// proof binds to the emitted on-chain round ID.
pub fn build_delegation_bundle_for_test(
    sk_override: Option<SpendingKey>,
    vote_end_time_override: Option<u64>,
) -> Result<
    (
        DelegationBundlePayload,
        SetupRoundFields,
        VoteProofDelegationData,
    ),
    Box<dyn std::error::Error + Send + Sync>,
> {
    let (prepared, round_id_fields) =
        prepare_delegation_bundle_for_test(sk_override, vote_end_time_override)?;
    let round_id = crate::payloads::derive_round_id(&round_id_fields);
    let (payload, vote_proof_data) = prepared.build_for_round_id(&round_id)?;
    Ok((payload, round_id_fields, vote_proof_data))
}

// ---------------------------------------------------------------------------
// Multi-delegation bundle builder (shared NC tree, parallel proof gen)
// ---------------------------------------------------------------------------

/// Build a note commitment Merkle tree from an arbitrary number of leaves.
///
/// Returns `(nc_root, levels)` where `levels[k]` contains all nodes at height k
/// in the subtree (padded to next power of two). The nc_root is the full-depth
/// root after folding through empty siblings up to `NOTE_COMMITMENT_TREE_DEPTH`.
fn build_shared_nc_tree(cmxs: &[MerkleHashOrchard]) -> (pallas::Base, Vec<Vec<MerkleHashOrchard>>) {
    let n = cmxs.len();
    assert!(n > 0, "need at least one leaf");

    let p = n.next_power_of_two();
    let subtree_levels = p.trailing_zeros() as usize; // log2(p)

    // Level 0: leaves, padded to power-of-two with empty leaves.
    let empty_leaf = MerkleHashOrchard::empty_leaf();
    let mut leaves = vec![empty_leaf; p];
    leaves[..n].copy_from_slice(cmxs);

    let mut levels: Vec<Vec<MerkleHashOrchard>> = Vec::with_capacity(subtree_levels + 1);
    levels.push(leaves);

    // Build internal subtree levels bottom-up.
    for k in 0..subtree_levels {
        let prev = &levels[k];
        let mut next_level = Vec::with_capacity(prev.len() / 2);
        for i in 0..prev.len() / 2 {
            next_level.push(MerkleHashOrchard::combine(
                Level::from(k as u8),
                &prev[2 * i],
                &prev[2 * i + 1],
            ));
        }
        levels.push(next_level);
    }

    // Fold subtree root through empty siblings for the remaining levels.
    let mut current = levels[subtree_levels][0];
    for level in subtree_levels..NOTE_COMMITMENT_TREE_DEPTH {
        let sibling = MerkleHashOrchard::empty_root(Level::from(level as u8));
        current = MerkleHashOrchard::combine(Level::from(level as u8), &current, &sibling);
    }

    (current.inner(), levels)
}

/// Build an authentication path for a leaf at `position` in the shared NC tree.
///
/// Uses concrete siblings from `levels` for the subtree portion, and empty
/// roots for levels above the subtree.
fn build_nc_auth_path(
    position: u32,
    levels: &[Vec<MerkleHashOrchard>],
    subtree_levels: usize,
) -> [MerkleHashOrchard; NOTE_COMMITMENT_TREE_DEPTH] {
    let mut auth_path = [MerkleHashOrchard::empty_leaf(); NOTE_COMMITMENT_TREE_DEPTH];

    for k in 0..subtree_levels {
        let sibling_idx = ((position as usize) >> k) ^ 1;
        auth_path[k] = levels[k][sibling_idx];
    }

    for (k, elem) in auth_path
        .iter_mut()
        .enumerate()
        .take(NOTE_COMMITMENT_TREE_DEPTH)
        .skip(subtree_levels)
    {
        *elem = MerkleHashOrchard::empty_root(Level::from(k as u8));
    }

    auth_path
}

struct DelegationInput {
    sk: SpendingKey,
    fvk: FullViewingKey,
    note_ext: Note,
    note_int: Note,
    ext_pos: u32,
    int_pos: u32,
    auth_path_ext: [MerkleHashOrchard; NOTE_COMMITMENT_TREE_DEPTH],
    auth_path_int: [MerkleHashOrchard; NOTE_COMMITMENT_TREE_DEPTH],
    imt_proof_ext: ImtProofData,
    imt_proof_int: ImtProofData,
}

/// Prepared multi-delegation witness data sharing a common note commitment root.
pub struct PreparedMultiDelegationBundles {
    inputs: Vec<DelegationInput>,
    nc_root: pallas::Base,
    total_note_value: u64,
}

impl PreparedMultiDelegationBundles {
    /// Build all delegation proofs using the round ID emitted by the create tx.
    pub fn build_for_round_id(
        self,
        round_id: &[u8],
    ) -> Result<
        Vec<(DelegationBundlePayload, VoteProofDelegationData)>,
        Box<dyn std::error::Error + Send + Sync>,
    > {
        let vote_round_id = vote_round_id_from_bytes(round_id)?;
        build_multi_delegation_payloads(
            self.inputs,
            self.nc_root,
            self.total_note_value,
            vote_round_id,
        )
    }
}

/// Prepare N delegation witnesses sharing a common note commitment tree.
///
/// The returned witnesses must be bound to the actual round ID emitted by
/// MsgCreateVotingSession before submitting MsgDelegateVote.
pub fn prepare_multi_delegation_bundles(
    count: usize,
) -> Result<
    (PreparedMultiDelegationBundles, SetupRoundFields),
    Box<dyn std::error::Error + Send + Sync>,
> {
    assert!(count > 0, "need at least one delegation");

    let note_value_ext = 8_000_000u64;
    let note_value_int = 7_000_000u64;
    let total_note_value = note_value_ext + note_value_int;

    // ---- Generate N spending keys and 2N notes ----
    let mut rng = OsRng;
    let mut per_delegation_data: Vec<(SpendingKey, Note, Note, FullViewingKey)> =
        Vec::with_capacity(count);
    let mut all_cmxs: Vec<MerkleHashOrchard> = Vec::with_capacity(2 * count);

    for _ in 0..count {
        let sk = SpendingKey::random(&mut rng);
        let fvk: FullViewingKey = (&sk).into();
        let recipient_ext = fvk.address_at(0u32, Scope::External);
        let recipient_int = fvk.address_at(0u32, Scope::Internal);

        let (_, _, dp1) = Note::dummy(&mut rng, None, NoteVersion::V3);
        let note_ext = Note::new(
            recipient_ext,
            NoteValue::from_raw(note_value_ext),
            Rho::from_nf_old(dp1.nullifier(&fvk)),
            NoteVersion::V3,
            &mut rng,
        );
        let (_, _, dp2) = Note::dummy(&mut rng, None, NoteVersion::V3);
        let note_int = Note::new(
            recipient_int,
            NoteValue::from_raw(note_value_int),
            Rho::from_nf_old(dp2.nullifier(&fvk)),
            NoteVersion::V3,
            &mut rng,
        );

        all_cmxs.push(MerkleHashOrchard::from_cmx(&ExtractedNoteCommitment::from(
            note_ext.commitment(),
        )));
        all_cmxs.push(MerkleHashOrchard::from_cmx(&ExtractedNoteCommitment::from(
            note_int.commitment(),
        )));

        per_delegation_data.push((sk, note_ext, note_int, fvk));
    }

    // ---- Build shared NC tree (2N leaves -> shared nc_root) ----
    let (nc_root, levels) = build_shared_nc_tree(&all_cmxs);
    let subtree_levels = all_cmxs.len().next_power_of_two().trailing_zeros() as usize;

    // ---- Shared round fields ----
    let imt = SpacedLeafImtProvider::new();
    let nf_imt_root = imt.root();

    let snapshot_blockhash = [0xAAu8; 32];
    let proposals_hash = [0xBBu8; 32];

    let snapshot_height: u64 = 42_000;
    let round_fields = SetupRoundFields {
        snapshot_height,
        snapshot_blockhash,
        proposals_hash,
        vote_end_time: FAR_FUTURE_VOTE_END_TIME,
        nullifier_imt_root: nf_imt_root.to_repr(),
        nc_root: nc_root.to_repr(),
    };
    // ---- Prepare per-delegation inputs (auth paths + IMT proofs for real notes) ----
    let mut inputs: Vec<DelegationInput> = Vec::with_capacity(count);
    for (i, (sk, note_ext, note_int, fvk)) in per_delegation_data.into_iter().enumerate() {
        let ext_pos = (2 * i) as u32;
        let int_pos = (2 * i + 1) as u32;

        let auth_path_ext = build_nc_auth_path(ext_pos, &levels, subtree_levels);
        let auth_path_int = build_nc_auth_path(int_pos, &levels, subtree_levels);

        let nf_ext_fp: pallas::Base = pallas::Base::from_repr(note_ext.nullifier(&fvk).to_bytes())
            .expect("note nullifier must be canonical Fp");
        let imt_proof_ext = imt.non_membership_proof(nf_ext_fp)?;

        let nf_int_fp: pallas::Base = pallas::Base::from_repr(note_int.nullifier(&fvk).to_bytes())
            .expect("note nullifier must be canonical Fp");
        let imt_proof_int = imt.non_membership_proof(nf_int_fp)?;

        inputs.push(DelegationInput {
            sk,
            fvk,
            note_ext,
            note_int,
            ext_pos,
            int_pos,
            auth_path_ext,
            auth_path_int,
            imt_proof_ext,
            imt_proof_int,
        });
    }

    Ok((
        PreparedMultiDelegationBundles {
            inputs,
            nc_root,
            total_note_value,
        },
        round_fields,
    ))
}

fn build_multi_delegation_payloads(
    inputs: Vec<DelegationInput>,
    nc_root: pallas::Base,
    total_note_value: u64,
    vote_round_id: pallas::Base,
) -> Result<
    Vec<(DelegationBundlePayload, VoteProofDelegationData)>,
    Box<dyn std::error::Error + Send + Sync>,
> {
    let count = inputs.len();
    // ---- Parallel proof generation (bounded parallelism) ----
    let max_parallel: usize = std::env::var("FIXTURE_GEN_THREADS")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or_else(|| {
            std::thread::available_parallelism()
                .map(|n| n.get())
                .unwrap_or(8)
        });
    eprintln!(
        "[multi-deleg] generating {} proofs with parallelism={}...",
        count, max_parallel
    );

    let mut results = Vec::with_capacity(count);
    let mut indexed_inputs: Vec<(usize, DelegationInput)> =
        inputs.into_iter().enumerate().collect();

    while !indexed_inputs.is_empty() {
        let chunk_size = max_parallel.min(indexed_inputs.len());
        let chunk: Vec<(usize, DelegationInput)> = indexed_inputs.drain(..chunk_size).collect();
        let handles: Vec<_> = chunk
            .into_iter()
            .map(|(i, input)| {
                std::thread::spawn(move || -> Result<
                (DelegationBundlePayload, VoteProofDelegationData),
                Box<dyn std::error::Error + Send + Sync>,
            > {
                let mut rng = OsRng;
                let imt = SpacedLeafImtProvider::new();
                let alpha = pallas::Scalar::random(&mut rng);
                let van_comm_rand = pallas::Base::random(&mut rng);
                let output_recipient = input.fvk.address_at(1u32, Scope::External);

                let note_inputs = vec![
                    RealNoteInput {
                        note: input.note_ext,
                        fvk: input.fvk.clone(),
                        merkle_path: MerklePath::from_parts(input.ext_pos, input.auth_path_ext),
                        imt_proof: input.imt_proof_ext,
                        scope: Scope::External,
                    },
                    RealNoteInput {
                        note: input.note_int,
                        fvk: input.fvk.clone(),
                        merkle_path: MerklePath::from_parts(input.int_pos, input.auth_path_int),
                        imt_proof: input.imt_proof_int,
                        scope: Scope::Internal,
                    },
                ];

                eprintln!("[multi-deleg] delegation {} building bundle + proof...", i);
                let bundle = build_delegation_bundle(
                    note_inputs,
                    &input.fvk,
                    alpha,
                    output_recipient,
                    vote_round_id,
                    nc_root,
                    van_comm_rand,
                    &imt,
                    &mut rng,
                    None,
                )
                .map_err(|e| format!("delegation {}: build_delegation_bundle: {}", i, e))?;

                let proof = create_delegation_proof(bundle.circuit, &bundle.instance)
                    .map_err(|e| format!("delegation {}: create_delegation_proof: {:?}", i, e))?;
                verify_delegation_proof(&proof, &bundle.instance)
                    .map_err(|e| format!("delegation {}: verify_delegation_proof: {}", i, e))?;
                eprintln!("[multi-deleg] delegation {} proof verified", i);

                // RedPallas signature
                let ask = SpendAuthorizingKey::from(&input.sk);
                let rsk = ask.randomize(&alpha);
                let rk_bytes = rk_bytes_from_instance(&bundle.instance);
                let nf_signed_bytes = bundle.instance.nf_signed.to_bytes();
                let cmx_new_bytes = bundle.instance.cmx_new.to_repr();
                let tx1_effects =
                    delegation_tx1_effects(&rk_bytes, &nf_signed_bytes, &cmx_new_bytes)?;
                let sighash = shielded_vote_circuits::tx1::sighash(&tx1_effects)
                    .map_err(|e| format!("delegation {} TX1 sighash: {e}", i))?;
                let sig = rsk.sign(&mut rng, &sighash);
                let sig_bytes: [u8; 64] = (&sig).into();

                let van_cmx_bytes = bundle.instance.van_comm.to_repr();
                let gov_null_bytes: Vec<[u8; 32]> =
                    bundle.instance.gov_null.iter().map(|g| g.to_repr()).collect();

                let payload = DelegationBundlePayload {
                    rk: rk_bytes.to_vec(),
                    spend_auth_sig: sig_bytes.to_vec(),
                    tx1_effects,
                    signed_note_nullifier: nf_signed_bytes.to_vec(),
                    cmx_new: cmx_new_bytes[..].to_vec(),
                    van_cmx: van_cmx_bytes[..].to_vec(),
                    gov_nullifiers: gov_null_bytes.iter().map(|b| b.to_vec()).collect(),
                    proof,
                };

                let vote_proof_data = VoteProofDelegationData {
                    sk: input.sk,
                    van_comm_rand,
                    vote_round_id,
                    total_note_value,
                    van_comm: bundle.instance.van_comm,
                    cmx_new: bundle.instance.cmx_new,
                };

                Ok((payload, vote_proof_data))
            })
            })
            .collect();

        for handle in handles {
            let result = handle
                .join()
                .map_err(|_| "delegation thread panicked".to_string())?;
            results.push(result?);
        }
    } // end chunk loop

    eprintln!("[multi-deleg] all {} bundles built and verified", count);
    Ok(results)
}

/// Build N delegation bundles using the legacy precomputed ID.
/// Live-chain tests should prefer `prepare_multi_delegation_bundles` so proofs
/// bind to the emitted on-chain round ID.
pub fn build_multi_delegation_bundles(
    count: usize,
) -> Result<
    (
        Vec<(DelegationBundlePayload, VoteProofDelegationData)>,
        SetupRoundFields,
    ),
    Box<dyn std::error::Error + Send + Sync>,
> {
    let (prepared, round_fields) = prepare_multi_delegation_bundles(count)?;
    let round_id = crate::payloads::derive_round_id(&round_fields);
    let bundles = prepared.build_for_round_id(&round_id)?;
    Ok((bundles, round_fields))
}

// ---------------------------------------------------------------------------
// Single-validator ceremony helpers
// ---------------------------------------------------------------------------

/// Ensure the chain validator's Pallas key is registered in the global registry.
///
/// In the per-round ceremony model, Pallas keys are registered once globally
/// (usually during chain init via MsgCreateValidatorWithPallasKey). This
/// function handles the case where the key wasn't registered during init.
///
/// Idempotent: if the key is already registered, the tx will be rejected by
/// the keeper and the error is ignored.
pub fn ensure_pallas_key_registered() {
    use crate::api::{broadcast_cosmos_msg, default_cosmos_tx_config, key_account_address};
    use crate::payloads::register_pallas_key_payload;

    let config = default_cosmos_tx_config();
    let validator_addr =
        key_account_address(&config.key_name, &config.home_dir).unwrap_or_else(|| {
            panic!(
                "failed to get account address for key '{}' from keyring at {}",
                config.key_name, config.home_dir
            )
        });

    // Read the chain validator's Pallas PK from disk.
    let pallas_pk_path = std::env::var("SVOTE_PALLAS_PK_PATH").unwrap_or_else(|_| {
        let home = std::env::var("HOME").expect("HOME env var must be set");
        format!("{}/.svoted/pallas.pk", home)
    });
    let pallas_pk_bytes = std::fs::read(&pallas_pk_path)
        .unwrap_or_else(|e| panic!("failed to read Pallas PK from {}: {}", pallas_pk_path, e));
    assert_eq!(
        pallas_pk_bytes.len(),
        32,
        "Pallas PK must be exactly 32 bytes"
    );

    eprintln!(
        "[E2E] Ensuring Pallas key registered for {}...",
        validator_addr
    );
    let mut msg = register_pallas_key_payload(&validator_addr, &pallas_pk_bytes);
    msg["@type"] = serde_json::json!("/svote.v1.MsgRegisterPallasKey");
    match broadcast_cosmos_msg(&msg, &config) {
        Ok((status, json)) => {
            let code = json.get("code").and_then(|c| c.as_i64()).unwrap_or(-1);
            if status == 200 && code == 0 {
                eprintln!("[E2E] Pallas key registered ✓");
                // Wait one block for state to commit.
                std::thread::sleep(std::time::Duration::from_millis(6000));
            } else {
                eprintln!(
                    "[E2E] Pallas key already registered (code={}), continuing",
                    code
                );
            }
        }
        Err(e) => eprintln!(
            "[E2E] Pallas key registration failed: {} (may be already registered)",
            e
        ),
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    #[test]
    fn single_delegation_uses_v3_notes() {
        let (prepared, _) = prepare_delegation_bundle_for_test(None, None).unwrap();
        assert!(prepared
            .note_inputs
            .iter()
            .all(|input| input.note.version() == NoteVersion::V3));
    }

    #[test]
    fn multi_delegation_uses_v3_notes() {
        let (prepared, _) = prepare_multi_delegation_bundles(2).unwrap();
        assert!(prepared.inputs.iter().all(|input| {
            input.note_ext.version() == NoteVersion::V3
                && input.note_int.version() == NoteVersion::V3
        }));
    }
}
