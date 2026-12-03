//! Real-proof E2E for the one-confirmation delegation + multi-proposal cast
//! path in a suite 1 (P-521 tally) round.
//!
//! The casts are built here from the circuits crate rather than the wallet
//! library, so the composite signature digest (with each action's
//! `ea_pk_digest`) and the bridge proofs are an independent check of the
//! wallet-to-chain contract.

use e2e_tests::{
    api::{
        commitment_tree_next_index, create_round_via_coordinator, get_round_ea_pk,
        post_helper_json, post_json, required_crypto_suite, tally_results,
        wait_for_committed_event_attr, wait_for_round_status, SESSION_STATUS_ACTIVE,
        SESSION_STATUS_FINALIZED,
    },
    payloads::{cast_vote_payload_real, delegate_and_cast_vote_batch_payload},
    setup::prepare_hotkey_delegations,
    sighash::{delegate_and_cast_vote_batch_sighash, DelegateAndCastVoteEffect},
};
use ff::{Field, PrimeField};
use pasta_curves::pallas;
use serde_json::Value;
use vote_commitment_tree::incrementalmerkletree::{Hashable, Level};
use vote_commitment_tree::{MerkleHashVote, TREE_DEPTH};
use voting_circuits::share_reveal::share_nullifier_hash;
use voting_circuits::suite1::{
    ea_pk_digest, prove_bridge, BridgeStatement, BridgeWitness, P521_POINT_BYTES, SUITE_ID,
};
use voting_circuits::vote_proof_suite1::{build_vote_proof, VoteProofBundle};
use voting_crypto_deps::rand::rngs::OsRng;
use voting_crypto_deps::zip32::{AccountId, Scope};
use zcash_voting::backend::orchard::keys::{FullViewingKey, SpendAuthorizingKey, SpendingKey};
use zcash_voting::backend::zcash_keys::keys::UnifiedSpendingKey;
use zcash_voting::types::{ShareCiphertext, SharePayload, WireP521Share};
use zcash_voting::wire::VoteShareWireV2;
use zcash_voting::{Network, VotingHotkey, BALLOT_DIVISOR};

/// Ballots the voter delegates; each single-share vote reveals all of them.
const BALLOTS: u64 = 3;

fn spending_key_for_hotkey(hotkey: &VotingHotkey) -> SpendingKey {
    let spending_key =
        UnifiedSpendingKey::from_seed(&hotkey.network(), hotkey.stored_secret(), AccountId::ZERO)
            .expect("derive voting hotkey spending key")
            .orchard()
            .clone();
    let address = FullViewingKey::from(&spending_key)
        .address_at(u64::from(hotkey.address_index()), Scope::External);
    assert_eq!(
        address.to_raw_address_bytes(),
        *hotkey.raw_orchard_address(),
        "derived voting key must own the delegated VAN"
    );
    spending_key
}

fn composite_digest(
    round_id: &[u8],
    van_cmx: &[u8],
    proposals: &[u32],
    bundles: &[VoteProofBundle],
    digest: [u8; 32],
) -> [u8; 32] {
    let effects = bundles
        .iter()
        .zip(proposals)
        .map(|(bundle, proposal_id)| DelegateAndCastVoteEffect {
            r_vpk: bundle.r_vpk_bytes,
            van_nullifier: bundle.instance.van_nullifier.to_repr(),
            vote_authority_note_new: bundle.instance.vote_authority_note_new.to_repr(),
            vote_commitment: bundle.instance.vote_commitment.to_repr(),
            proposal_id: *proposal_id,
            ea_pk_digest: Some(digest),
        })
        .collect::<Vec<_>>();
    delegate_and_cast_vote_batch_sighash(
        round_id.try_into().expect("32-byte round id"),
        van_cmx
            .try_into()
            .expect("32-byte delegation VAN commitment"),
        &effects,
    )
}

fn single_leaf_path() -> [pallas::Base; TREE_DEPTH] {
    std::array::from_fn(|level| MerkleHashVote::empty_root(Level::from(level as u8)).inner())
}

fn single_leaf_root(leaf: pallas::Base) -> pallas::Base {
    single_leaf_path()
        .into_iter()
        .fold(leaf, vote_commitment_tree::poseidon_hash)
}

/// Builds the helper wire v2 request for share 0 of a single-share vote,
/// proving its bridge under the round key.
fn share_zero_request(
    round_id: &[u8],
    round_key: &[u8; P521_POINT_BYTES],
    proposal_id: u32,
    vote_decision: u32,
    bundle: &VoteProofBundle,
    vc_position: u64,
) -> Value {
    let share = &bundle.shares[0];
    let statement = BridgeStatement {
        suite_id: SUITE_ID,
        round_id: round_id.try_into().expect("32-byte round id"),
        proposal_id,
        vote_decision,
        nullifier: share_nullifier_hash(
            bundle.instance.vote_commitment,
            pallas::Base::zero(),
            bundle.share_blinds[0],
        )
        .to_repr(),
        commitment: share.commitment,
        a: share.a,
        b: share.b,
        round_key: *round_key,
    };
    let witness = BridgeWitness {
        value: share.value,
        rho: share.rho,
        r: share.r,
    };
    let bridge_proof = prove_bridge(&witness, &statement).expect("bridge proof");
    let payload = SharePayload {
        vote_round_id: hex::encode(round_id),
        shares_hash: bundle.shares_hash.to_repr().to_vec(),
        proposal_id,
        vote_decision,
        enc_share: ShareCiphertext::P521(WireP521Share {
            share_index: 0,
            commitment: share.commitment.to_vec(),
            ciphertext: [share.a, share.b].concat(),
            bridge_proof: bridge_proof.to_vec(),
        }),
        tree_position: vc_position,
        all_enc_shares: Vec::new(),
        share_comms: bundle
            .share_comms
            .iter()
            .map(|comm| comm.to_repr().to_vec())
            .collect(),
        primary_blind: bundle.share_blinds[0].to_repr().to_vec(),
    };
    let json = VoteShareWireV2::from_payload(&payload, Some(vc_position), 0)
        .expect("helper wire v2 request")
        .to_json()
        .expect("serialize helper wire v2 request");
    serde_json::from_str(&json).expect("wire v2 JSON")
}

#[test]
#[ignore = "requires running suite 1 chain + helper server"]
fn atomic_delegate_cast_real_proofs_helper_and_tally() {
    if required_crypto_suite() == 0 {
        eprintln!("skipping: the chain has not activated suite 1, which this test needs");
        return;
    }
    let hotkey = VotingHotkey::from_stored_secret(&[0x6a; 64], Network::Testnet).expect("hotkey");
    let vote_sk = spending_key_for_hotkey(&hotkey);
    let vote_end = std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .unwrap()
        .as_secs()
        + 180;
    let (prepared, session) =
        prepare_hotkey_delegations(&[(&hotkey, BALLOTS * BALLOT_DIVISOR)], vote_end)
            .expect("prepare delegation");
    let round_hex = create_round_via_coordinator(session, None);
    let round_id = hex::decode(&round_hex).expect("round hex");
    let (delegation, proof_data) = prepared
        .build_for_round_id(&round_id)
        .expect("real delegation proof")
        .pop()
        .expect("one delegation");
    wait_for_round_status(&round_hex, SESSION_STATUS_ACTIVE, 180_000, 2_000).expect("round active");
    let round_key: [u8; P521_POINT_BYTES] = get_round_ea_pk(&round_hex)
        .expect("ea pk")
        .try_into()
        .expect("suite 1 ea_pk is 67 bytes");
    let digest = ea_pk_digest(SUITE_ID, &round_key);

    let initial_authority = voting_circuits::MAX_PROPOSAL_AUTHORITY;
    let proposals = [1u32, 2u32];
    let mut alphas = Vec::new();
    let mut bundles: Vec<VoteProofBundle> = Vec::new();
    for (index, proposal_id) in proposals.into_iter().enumerate() {
        let alpha = pallas::Scalar::random(&mut OsRng);
        let authority = if index == 0 {
            initial_authority
        } else {
            initial_authority - (1u64 << proposals[0])
        };
        let bundle = build_vote_proof(
            &vote_sk,
            hotkey.address_index(),
            proof_data.total_note_value,
            proof_data.van_comm_rand,
            proof_data.vote_round_id,
            single_leaf_path(),
            0,
            0,
            proposal_id,
            1,
            &round_key,
            alpha,
            authority,
            true,
        )
        .expect("real chained cast proof");
        if index == 0 {
            assert_eq!(
                bundle.instance.vote_comm_tree_root,
                single_leaf_root(proof_data.van_comm)
            );
        } else {
            assert_eq!(
                bundle.instance.vote_comm_tree_root,
                single_leaf_root(bundles[0].instance.vote_authority_note_new)
            );
        }
        alphas.push(alpha);
        bundles.push(bundle);
    }

    let sighash = composite_digest(&round_id, &delegation.van_cmx, &proposals, &bundles, digest);
    let ask = SpendAuthorizingKey::from(&vote_sk);
    let signed_votes = || {
        bundles
            .iter()
            .zip(alphas.iter())
            .zip(proposals)
            .map(|((bundle, alpha), proposal_id)| {
                let signature = ask.randomize(alpha).sign(&mut OsRng, &sighash);
                let signature: [u8; 64] = (&signature).into();
                let mut cast = cast_vote_payload_real(
                    &round_id,
                    0,
                    &bundle.instance.van_nullifier.to_repr(),
                    &bundle.instance.vote_authority_note_new.to_repr(),
                    &bundle.instance.vote_commitment.to_repr(),
                    proposal_id,
                    &bundle.proof,
                    &bundle.r_vpk_bytes,
                    &signature,
                );
                cast["ea_pk_digest"] =
                    base64::Engine::encode(&base64::engine::general_purpose::STANDARD, digest)
                        .into();
                cast
            })
            .collect()
    };
    let request = delegate_and_cast_vote_batch_payload(&round_id, &delegation, signed_votes());
    let pre_index = commitment_tree_next_index(&round_hex).unwrap_or(0);
    let (status, result) = post_json("/shielded-vote/v1/delegate-and-cast-vote-batch", &request)
        .expect("submit atomic delegation/cast");
    assert_eq!(status, 200, "atomic delegation/cast: {result:?}");
    assert_eq!(
        result.get("code").and_then(Value::as_i64),
        Some(0),
        "{result:?}"
    );
    let tx_hash = result
        .get("tx_hash")
        .and_then(Value::as_str)
        .expect("broadcast response tx_hash");
    let final_van_position: u64 = wait_for_committed_event_attr(
        tx_hash,
        "delegate_and_cast_vote_batch",
        "final_van_leaf_index",
        90,
    )
    .expect("committed final VAN position")
    .parse()
    .expect("numeric final VAN position");
    let vc_positions = wait_for_committed_event_attr(
        tx_hash,
        "delegate_and_cast_vote_batch",
        "vote_commitment_leaf_indices",
        90,
    )
    .expect("committed VC positions")
    .split(',')
    .map(|position| position.parse::<u64>().expect("numeric VC position"))
    .collect::<Vec<_>>();
    assert_eq!(vc_positions.len(), bundles.len());
    assert_eq!(
        vc_positions,
        vec![final_van_position + 1, final_van_position + 2]
    );
    assert!(final_van_position >= pre_index);
    assert!(
        commitment_tree_next_index(&round_hex)
            .map(|next| next >= final_van_position + 3)
            .unwrap_or(false),
        "atomic transaction's three leaves must be committed"
    );

    // Each vote is single-share, so share 0 carries all its ballots. The
    // helper checks its bridge, proves ZKP3' and reveals it.
    for (index, bundle) in bundles.iter().enumerate() {
        let share = share_zero_request(
            &round_id,
            &round_key,
            proposals[index],
            1,
            bundle,
            vc_positions[index],
        );
        let (share_status, share_result) =
            post_helper_json("/shielded-vote/v1/shares", &share).expect("queue share");
        assert!(
            share_status == 200 || share_status == 202,
            "helper rejected share: {share_result:?}"
        );
    }

    // Re-sign the same effects so this is a distinct transaction rather than an
    // idempotent rebroadcast of the already-committed transaction hash.
    let replay_request =
        delegate_and_cast_vote_batch_payload(&round_id, &delegation, signed_votes());
    assert_ne!(replay_request, request);
    let (replay_status, replay) = post_json(
        "/shielded-vote/v1/delegate-and-cast-vote-batch",
        &replay_request,
    )
    .expect("replay request");
    assert_ne!(replay.get("code").and_then(Value::as_i64), Some(0));
    assert!(
        replay_status == 422 || replay_status == 200,
        "replay: {replay:?}"
    );

    wait_for_round_status(&round_hex, SESSION_STATUS_FINALIZED, 420_000, 2_000)
        .expect("round finalized");
    let results = tally_results(&round_hex);
    assert_eq!(results.get(&(1, 1)).copied(), Some(BALLOTS), "{results:?}");
    assert_eq!(results.get(&(2, 1)).copied(), Some(BALLOTS), "{results:?}");
}
