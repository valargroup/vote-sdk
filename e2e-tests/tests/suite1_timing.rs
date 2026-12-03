//! G5 timings for a suite 1 round on a local devnet: the P-521 ceremony to
//! ACTIVE, blocks carrying many reveals, and the threshold tally with every
//! (proposal, option) bucket populated.
//!
//! Eight voters each cast one atomic batch of single-share votes over every
//! proposal, choosing a different option per proposal, so each of the
//! `proposals × 8` buckets holds exactly one share. All shares go to the
//! helper with one shared `submit_at`, so their reveals arrive together. Raise
//! the helper's `max_concurrent_proofs_v3` to pack more reveals per block.
//!
//! The figures are printed, not asserted: deadlines belong to validator
//! hardware. `SVOTE_E2E_TIMING_PROPOSALS` (default 50) sets the proposal
//! count and `SVOTE_E2E_VOTE_WINDOW_SECS` (default 1500) the voting window.

use e2e_tests::{
    api::{
        self, accepted_tx_hash, create_round_via_coordinator, get_round, leaf_indices, post_json,
        tally_results, wait_for_round_status, SESSION_STATUS_ACTIVE, SESSION_STATUS_FINALIZED,
        SESSION_STATUS_TALLYING,
    },
    payloads::delegate_vote_payload,
    setup::prepare_hotkey_delegations,
    tree_transport::ReqwestTreeTransport,
    wallet::{van_witness, Voter},
};
use serde_json::{json, Value};
use std::sync::Arc;
use std::time::{Duration, Instant};
use vote_commitment_tree::TreeClient;
use vote_commitment_tree_client::http_sync_api::HttpTreeSyncApi;
use zcash_voting::vote::{commit_atomic_vote_batch, VanWitness};
use zcash_voting::wire::DraftVote;
use zcash_voting::{NoopProgressReporter, VotingHotkey, BALLOT_DIVISOR};

const OPTIONS: u32 = 8;

fn log(msg: &str) {
    eprintln!("[G5] {msg}");
}

fn now_secs() -> u64 {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .expect("system clock before unix epoch")
        .as_secs()
}

fn env_u64(name: &str, default: u64) -> u64 {
    std::env::var(name)
        .ok()
        .and_then(|value| value.parse().ok())
        .unwrap_or(default)
}

/// CometBFT RPC base URL, from `SVOTE_NODE_URL` (`tcp://host:port`).
fn rpc_url() -> String {
    std::env::var("SVOTE_NODE_URL")
        .unwrap_or_else(|_| "tcp://localhost:26657".to_string())
        .replace("tcp://", "http://")
}

/// GETs a CometBFT RPC method and returns its `result`.
fn rpc(method: &str) -> Value {
    let url = format!("{}/{method}", rpc_url());
    let json: Value = api::client()
        .get(&url)
        .send()
        .and_then(|resp| resp.json())
        .unwrap_or_else(|e| panic!("GET {url}: {e}"));
    json.get("result")
        .cloned()
        .unwrap_or_else(|| panic!("GET {url}: no result: {json}"))
}

fn latest_height() -> u64 {
    rpc("status")["sync_info"]["latest_block_height"]
        .as_str()
        .and_then(|h| h.parse().ok())
        .expect("latest height")
}

/// Seconds since midnight UTC of a block header's RFC 3339 time.
fn block_time(height: u64) -> f64 {
    let time = rpc(&format!("block?height={height}"))["block"]["header"]["time"]
        .as_str()
        .expect("header time")
        .to_string();
    let clock = &time[11..time.len() - 1];
    let mut parts = clock.split(':');
    let mut next = || {
        parts
            .next()
            .expect("clock field")
            .parse::<f64>()
            .expect("number")
    };
    next() * 3600.0 + next() * 60.0 + next()
}

/// Number of transactions in a block that emitted a `reveal_share` event.
fn reveals_in_block(height: u64) -> usize {
    rpc(&format!("block_results?height={height}"))["txs_results"]
        .as_array()
        .map_or(0, |txs| {
            txs.iter()
                .filter(|tx| {
                    tx["events"]
                        .as_array()
                        .is_some_and(|events| events.iter().any(|e| e["type"] == "reveal_share"))
                })
                .count()
        })
}

/// `count` proposals with eight options each, in the create-session JSON shape.
fn proposals_json(count: u32) -> Value {
    (1..=count)
        .map(|id| {
            json!({
                "id": id,
                "title": format!("Proposal {id}"),
                "options": (0..OPTIONS)
                    .map(|index| json!({ "index": index, "label": format!("Option {index}") }))
                    .collect::<Vec<_>>(),
            })
        })
        .collect::<Vec<_>>()
        .into()
}

#[test]
#[ignore = "requires running suite 1 chain + helper server; long"]
fn suite1_g5_timings() {
    if api::required_crypto_suite() == 0 {
        eprintln!("skipping: the chain has not activated suite 1, which this test needs");
        return;
    }
    let proposals = env_u64("SVOTE_E2E_TIMING_PROPOSALS", 50) as u32;
    assert!((1..=50).contains(&proposals));
    let vote_end = now_secs() + env_u64("SVOTE_E2E_VOTE_WINDOW_SECS", 1500);

    // Voter v has v + 1 ballots and picks option (v + p) % 8 on proposal p.
    let mut voters: Vec<Voter> = (0..OPTIONS)
        .map(|v| Voter::new(format!("voter-{v}"), 0x50 + v as u8, u64::from(v) + 1))
        .collect();
    let hotkeys: Vec<(&VotingHotkey, u64)> = voters
        .iter()
        .map(|voter| (&voter.hotkey, voter.ballots * BALLOT_DIVISOR))
        .collect();
    let (prepared, fields) =
        prepare_hotkey_delegations(&hotkeys, vote_end).expect("prepare delegations");

    // ---- Ceremony ----
    let created = Instant::now();
    let round_hex = create_round_via_coordinator(fields.clone(), Some(proposals_json(proposals)));
    let round_id = hex::decode(&round_hex).expect("round hex");
    wait_for_round_status(&round_hex, SESSION_STATUS_ACTIVE, 180_000, 250).expect("ACTIVE");
    log(&format!(
        "ceremony: create to ACTIVE in {:?} ({proposals} proposals x {OPTIONS} options)",
        created.elapsed()
    ));
    let round = get_round(&round_hex).expect("round");
    for line in round["ceremony_log"].as_array().into_iter().flatten() {
        log(&format!("  {}", line.as_str().unwrap_or_default()));
    }
    let ea_pk = api::get_round_ea_pk(&round_hex).expect("ea_pk");

    // ---- Delegations and witnesses ----
    let delegations = prepared
        .build_for_round_id(&round_id)
        .expect("delegation proofs");
    for (voter, (delegation, data)) in voters.iter_mut().zip(&delegations) {
        let (status, json) = post_json(
            "/shielded-vote/v1/delegate-vote",
            &delegate_vote_payload(&round_id, delegation),
        )
        .expect("delegate-vote");
        let tx_hash = accepted_tx_hash("delegate-vote", status, &json);
        let position = leaf_indices(&tx_hash, "delegate_vote", "leaf_index")[0];
        voter.store_delegation(&round_hex, &ea_pk, &fields, delegation, data, position);
    }
    let (anchor_height, _, _) = api::commitment_tree_latest(&round_hex).expect("tree");
    let anchor_height = anchor_height as u32;
    let mut tree = TreeClient::empty();
    for voter in &voters {
        tree.mark_position(voter.van_position);
    }
    let sync_api =
        HttpTreeSyncApi::new(&api::base_url(), &round_hex, Arc::new(ReqwestTreeTransport));
    tree.sync(&sync_api).expect("tree sync");
    let witnesses: Vec<VanWitness> = voters
        .iter()
        .map(|voter| van_witness(&tree, voter.van_position, anchor_height))
        .collect();

    // ---- Casts: one atomic batch per voter, built in parallel ----
    let proving = Instant::now();
    let batches: Vec<(Vec<DraftVote>, zcash_voting::vote::SignedVoteBatch)> =
        std::thread::scope(|scope| {
            let handles: Vec<_> = voters
                .iter()
                .zip(&witnesses)
                .enumerate()
                .map(|(v, (voter, witness))| {
                    let round_hex = &round_hex;
                    scope.spawn(move || {
                        let drafts: Vec<DraftVote> = (1..=proposals)
                            .map(|p| DraftVote {
                                proposal_id: p,
                                choice: (v as u32 + p) % OPTIONS,
                                num_options: OPTIONS,
                                vc_tree_position: 0,
                                single_share: true,
                            })
                            .collect();
                        let signed = commit_atomic_vote_batch(
                            &voter.db,
                            round_hex,
                            0,
                            &drafts,
                            witness,
                            voter.signer(),
                            &NoopProgressReporter,
                        )
                        .expect("commit batch");
                        (drafts, signed)
                    })
                })
                .collect();
            handles
                .into_iter()
                .map(|handle| handle.join().expect("prover thread"))
                .collect()
        });
    log(&format!(
        "casts: {} ZKP2' proofs and bridges built in {:?}",
        proposals * OPTIONS,
        proving.elapsed()
    ));

    let mut placements = Vec::new();
    for ((drafts, signed), voter) in batches.iter().zip(&voters) {
        let body: Value = serde_json::from_str(&signed.batch_json).expect("batch JSON");
        let (status, json) =
            post_json("/shielded-vote/v1/cast-vote-batch", &body).expect("cast-vote-batch");
        let tx_hash = accepted_tx_hash("cast-vote-batch", status, &json);
        let vcs = leaf_indices(&tx_hash, "cast_vote_batch", "vote_commitment_leaf_indices");
        placements.extend(
            drafts
                .iter()
                .zip(vcs)
                .map(|(draft, vc)| (voter, draft.clone(), vc)),
        );
    }

    // ---- Reveals: every share released at one submit_at ----
    let release_at = now_secs() + 20;
    for (voter, draft, vc) in &placements {
        voter.send_shares(&round_hex, draft.proposal_id, *vc, release_at);
    }
    let first_height = latest_height();
    let wanted = placements.len();
    log(&format!(
        "reveals: {wanted} shares queued for submit_at {release_at}"
    ));
    let reveal_deadline = Instant::now() + Duration::from_secs(1200);
    let mut per_block: Vec<(u64, usize)> = Vec::new();
    let mut next = first_height + 1;
    while per_block.iter().map(|(_, n)| n).sum::<usize>() < wanted {
        assert!(Instant::now() < reveal_deadline, "reveals did not all land");
        // The latest block's results may not be stored yet.
        if next >= latest_height() {
            std::thread::sleep(Duration::from_millis(500));
            continue;
        }
        per_block.push((next, reveals_in_block(next)));
        next += 1;
    }
    // Each block's interval is read from the header of the block after it.
    while latest_height() < next {
        std::thread::sleep(Duration::from_millis(500));
    }
    let busiest = per_block.iter().max_by_key(|(_, n)| *n).copied().unwrap();
    let interval = |height: u64| block_time(height + 1) - block_time(height);
    let mut idle: Vec<f64> = per_block
        .iter()
        .filter(|(_, n)| *n == 0)
        .map(|(h, _)| interval(*h))
        .collect();
    idle.sort_by(f64::total_cmp);
    let idle_median = idle.get(idle.len() / 2).copied().unwrap_or(f64::NAN);
    for (height, count) in per_block.iter().filter(|(_, n)| *n > 0) {
        log(&format!(
            "  block {height}: {count} reveals, {:.3}s to the next block",
            interval(*height)
        ));
    }
    log(&format!(
        "busiest block {} carried {} reveals; idle blocks take {idle_median:.3}s",
        busiest.0, busiest.1
    ));

    // ---- Tally ----
    let wait_ms = (vote_end.saturating_sub(now_secs()) + 120) * 1000;
    wait_for_round_status(&round_hex, SESSION_STATUS_TALLYING, wait_ms, 250).expect("TALLYING");
    let tallying = Instant::now();
    let tallying_height = latest_height();
    wait_for_round_status(&round_hex, SESSION_STATUS_FINALIZED, 600_000, 250).expect("FINALIZED");
    log(&format!(
        "tally: TALLYING to FINALIZED in {:?} ({} blocks) for {wanted} populated entries",
        tallying.elapsed(),
        latest_height() - tallying_height
    ));

    let results = tally_results(&round_hex);
    for (voter_index, voter) in voters.iter().enumerate() {
        for p in 1..=proposals {
            let bucket = (p, (voter_index as u32 + p) % OPTIONS);
            assert_eq!(
                results.get(&bucket).copied(),
                Some(voter.ballots),
                "{bucket:?}"
            );
        }
    }
    log("all totals match the cast ballots");
}
