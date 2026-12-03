//! E2E test of a suite 1 (P-521 tally) round through the zcash_voting wallet
//! library: ceremony → delegation (ZKP #1) → tree sync → ZKP2' casts in single
//! and batch form plus a last-moment single-share vote → helper wire v2
//! (bridge checks, ZKP3', reveal) → threshold tally → finalize.
//!
//! Each voter is its own wallet database driven through the public API, so
//! the chain checks the wallet's proofs, bridges and `ea_pk_digest`-bound
//! signatures, and the helper accepts and reveals the wallet's shares.
//!
//! Requires a chain whose new rounds are suite 1
//! (`SVOTE_SUITE1_ACTIVATION_HEIGHT=1`) with every validator's P-521 key
//! registered, and the helper enabled.

use base64::{engine::general_purpose::STANDARD as BASE64, Engine};
use e2e_tests::{
    api::{
        self, accepted_tx_hash, create_round_via_coordinator, get_round, helper_server_url,
        leaf_indices, post_helper_json, post_json, tally_results, wait_for_round_status,
        SESSION_STATUS_ACTIVE, SESSION_STATUS_FINALIZED, SESSION_STATUS_TALLYING,
    },
    payloads::delegate_vote_payload,
    setup::prepare_hotkey_delegations,
    tree_transport::ReqwestTreeTransport,
    wallet::{van_witness, Voter},
};
use serde_json::Value;
use std::collections::BTreeMap;
use std::sync::Arc;
use vote_commitment_tree::TreeClient;
use vote_commitment_tree_client::http_sync_api::HttpTreeSyncApi;
use zcash_voting::vote::{commit_atomic_vote_batch, CommittedVote};
use zcash_voting::wire::{DraftVote, VoteCommitmentWire};
use zcash_voting::{NoopProgressReporter, VotingHotkey, BALLOT_DIVISOR};

const P521_KEY_BYTES: usize = 67;

fn log_step(step: &str, msg: &str) {
    eprintln!("[E2E-suite1] {}: {}", step, msg);
}

fn now_secs() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .expect("system clock before unix epoch")
        .as_secs()
}

#[test]
#[ignore = "requires running suite 1 chain + helper server"]
fn voting_flow_zcash_voting_path() {
    // Distinct weights so every tally bucket identifies its votes.
    let mut voters = [
        Voter::new("single", 0x42, 2),
        Voter::new("batch", 0x43, 3),
        Voter::new("last-moment", 0x44, 5),
    ];

    // ---- Step 0: The suite this chain requires ----
    if api::required_crypto_suite() == 0 {
        eprintln!("skipping: the chain has not activated suite 1, which this test needs");
        return;
    }

    let window_secs: u64 = std::env::var("SVOTE_E2E_VOTE_WINDOW_SECS")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(420);
    let vote_end = now_secs() + window_secs;
    let hotkeys: Vec<(&VotingHotkey, u64)> = voters
        .iter()
        .map(|voter| (&voter.hotkey, voter.ballots * BALLOT_DIVISOR))
        .collect();
    let (prepared, session_fields) =
        prepare_hotkey_delegations(&hotkeys, vote_end).expect("prepare delegations");

    // ---- Step 1: Create the round through the coordinator flow ----
    log_step("Step 1", "propose create voting session coordinator action");
    let round_id_hex = create_round_via_coordinator(session_fields.clone(), None);
    let round_id = hex::decode(&round_id_hex).expect("round_id should be hex");

    // ---- Step 2: Ceremony to ACTIVE on P-521 ----
    let ceremony_start = std::time::Instant::now();
    wait_for_round_status(&round_id_hex, SESSION_STATUS_ACTIVE, 180_000, 1_000)
        .expect("round should become ACTIVE via per-round ceremony");
    log_step(
        "Step 2",
        &format!("ACTIVE after {:?} (ceremony)", ceremony_start.elapsed()),
    );
    let round = get_round(&round_id_hex).expect("ACTIVE round");
    assert_eq!(round.get("crypto_suite").and_then(Value::as_u64), Some(1));
    let ea_pk = api::get_round_ea_pk(&round_id_hex).expect("ACTIVE round has ea_pk");
    assert_eq!(ea_pk.len(), P521_KEY_BYTES, "suite 1 ea_pk is SEC1 P-521");
    let validators = round
        .get("ceremony_validators")
        .and_then(Value::as_array)
        .map_or(0, Vec::len);
    let threshold = round.get("threshold").and_then(Value::as_u64).unwrap_or(0);
    let feldman = round
        .get("feldman_commitments")
        .and_then(Value::as_array)
        .map_or(0, Vec::len);
    log_step(
        "Step 2",
        &format!("validators={validators} threshold={threshold} feldman={feldman}"),
    );
    if validators >= 2 {
        assert!(
            threshold >= 2,
            "threshold should be >= 2 for {validators} validators"
        );
        assert_eq!(feldman, threshold as usize);
    }

    // ---- Step 3: Delegate each voter (ZKP #1) ----
    log_step(
        "Step 3",
        "building delegation proofs for the emitted round ID",
    );
    let delegations = prepared
        .build_for_round_id(&round_id)
        .expect("build delegation bundles");
    for (voter, (delegation, data)) in voters.iter_mut().zip(&delegations) {
        let (status, json) = post_json(
            "/shielded-vote/v1/delegate-vote",
            &delegate_vote_payload(&round_id, delegation),
        )
        .expect("POST delegate-vote");
        let tx_hash = accepted_tx_hash("delegate-vote", status, &json);
        let position = leaf_indices(&tx_hash, "delegate_vote", "leaf_index")[0];
        voter.store_delegation(
            &round_id_hex,
            &ea_pk,
            &session_fields,
            delegation,
            data,
            position,
        );
        log_step("Step 3", &format!("{} VAN at {position}", voter.name));
    }

    // ---- Step 4: Sync the tree and witness each VAN ----
    let (anchor_height, _, _) =
        api::commitment_tree_latest(&round_id_hex).expect("tree after delegations");
    let anchor_height = anchor_height as u32;
    let mut tree_client = TreeClient::empty();
    for voter in &voters {
        tree_client.mark_position(voter.van_position);
    }
    let sync_api = HttpTreeSyncApi::new(
        &api::base_url(),
        &round_id_hex,
        Arc::new(ReqwestTreeTransport),
    );
    tree_client.sync(&sync_api).expect("TreeClient sync");
    let witness = |position: u64| van_witness(&tree_client, position, anchor_height);
    let draft = |proposal_id, choice, single_share| DraftVote {
        proposal_id,
        choice,
        num_options: 2,
        vc_tree_position: 0,
        single_share,
    };
    let mut expected: BTreeMap<(u32, u32), u64> = BTreeMap::new();
    let mut shares_sent = 0;

    // ---- Step 5: Single cast (ZKP2', 16 bridged shares) ----
    let [single, batch, last_moment] = &voters;
    let cast_single = |voter: &Voter, draft: DraftVote| -> u64 {
        let committed = CommittedVote::commit(
            &voter.db,
            &round_id_hex,
            0,
            &draft,
            &witness(voter.van_position),
            voter.signer(),
            &NoopProgressReporter,
        )
        .expect("commit suite 1 vote");
        let signed = committed
            .signed_commitment(&voter.db)
            .expect("signed commitment");
        assert!(signed.ea_pk_digest.is_some(), "suite 1 commitment");
        let wire = VoteCommitmentWire::try_from(&signed).expect("cast wire");
        assert!(
            wire.ea_pk_digest.is_some(),
            "suite 1 casts carry ea_pk_digest"
        );
        let body = serde_json::to_value(&wire).expect("cast JSON");
        let (status, json) = post_json("/shielded-vote/v1/cast-vote", &body).expect("cast-vote");
        let tx_hash = accepted_tx_hash("cast-vote", status, &json);
        let vc = leaf_indices(&tx_hash, "cast_vote", "leaf_index")[1];
        let sent = if draft.single_share { 1 } else { 16 };
        assert_eq!(
            voter
                .share_requests(&round_id_hex, draft.proposal_id, vc, 0)
                .len(),
            sent
        );
        vc
    };
    log_step("Step 5", "single cast: proposal 1, choice 1");
    let vc = cast_single(single, draft(1, 1, false));
    // A share whose bridge does not verify is refused at intake, before the
    // helper acknowledges it.
    let mut tampered = single.share_requests(&round_id_hex, 1, vc, 0).remove(0);
    let mut proof = BASE64
        .decode(tampered["p521_share"]["bridge_proof"].as_str().unwrap())
        .unwrap();
    proof[0] ^= 1;
    tampered["p521_share"]["bridge_proof"] = BASE64.encode(proof).into();
    let (status, json) =
        post_helper_json("/shielded-vote/v1/shares", &tampered).expect("POST tampered share");
    assert_eq!(status, 400, "tampered bridge must be refused: {json:?}");
    shares_sent += single.send_shares(&round_id_hex, 1, vc, 0);
    *expected.entry((1, 1)).or_default() += single.ballots;

    // ---- Step 6: Batch cast (two ZKP2' actions in one transaction) ----
    log_step(
        "Step 6",
        "batch cast: proposal 1 choice 0, proposal 2 choice 1",
    );
    let drafts = [draft(1, 0, false), draft(2, 1, false)];
    let signed = commit_atomic_vote_batch(
        &batch.db,
        &round_id_hex,
        0,
        &drafts,
        &witness(batch.van_position),
        batch.signer(),
        &NoopProgressReporter,
    )
    .expect("commit suite 1 batch");
    assert!(signed
        .commitments
        .iter()
        .all(|vote| vote.ea_pk_digest.is_some()));
    let body: Value = serde_json::from_str(&signed.batch_json).expect("batch JSON");
    let (status, json) =
        post_json("/shielded-vote/v1/cast-vote-batch", &body).expect("cast-vote-batch");
    let tx_hash = accepted_tx_hash("cast-vote-batch", status, &json);
    let vcs = leaf_indices(&tx_hash, "cast_vote_batch", "vote_commitment_leaf_indices");
    assert_eq!(vcs.len(), drafts.len());
    for (draft, vc) in drafts.iter().zip(vcs) {
        let sent = batch.send_shares(&round_id_hex, draft.proposal_id, vc, 0);
        assert_eq!(sent, 16);
        shares_sent += sent;
        *expected
            .entry((draft.proposal_id, draft.choice))
            .or_default() += batch.ballots;
    }

    // ---- Step 7: Last-moment single-share vote (share 0 carries the weight) ----
    log_step(
        "Step 7",
        "last-moment single-share vote: proposal 2, choice 0",
    );
    let vc = cast_single(last_moment, draft(2, 0, true));
    shares_sent += last_moment.send_shares(&round_id_hex, 2, vc, 0);
    *expected.entry((2, 0)).or_default() += last_moment.ballots;
    log_step(
        "Step 7",
        &format!(
            "{shares_sent} shares accepted by helper {}",
            helper_server_url()
        ),
    );

    // ---- Step 8: Threshold tally ----
    let wait_ms = (vote_end.saturating_sub(now_secs()) + 120) * 1000;
    log_step(
        "Step 8",
        &format!("waiting up to {}s for TALLYING", wait_ms / 1000),
    );
    wait_for_round_status(&round_id_hex, SESSION_STATUS_TALLYING, wait_ms, 3_000)
        .expect("wait for TALLYING");
    let tally_start = std::time::Instant::now();
    wait_for_round_status(&round_id_hex, SESSION_STATUS_FINALIZED, 180_000, 1_000)
        .expect("wait for FINALIZED (threshold tally)");
    log_step(
        "Step 8",
        &format!(
            "FINALIZED {:?} after TALLYING was observed",
            tally_start.elapsed()
        ),
    );

    let results = tally_results(&round_id_hex);
    log_step(
        "Step 8",
        &format!("tally {results:?}, expected {expected:?}"),
    );
    for (bucket, ballots) in &expected {
        assert_eq!(
            results.get(bucket).copied(),
            Some(*ballots),
            "tally for (proposal, decision) {bucket:?}"
        );
    }
    assert!(
        results
            .iter()
            .all(|(bucket, total)| expected.contains_key(bucket) || *total == 0),
        "unexpected nonzero tally entries: {results:?}"
    );
    log_step(
        "Done",
        "suite 1 wallet path: delegate → casts → helper → tally ✓",
    );
}
