//! Voter throughput stress test: builds round-bound proofs and submits them to a
//! real chain, measuring server load throughput across all submission phases,
//! including share reveals (real ZKP #3 via helper server).
//!
//! Tally (partial decryption + BSGS solve) is benchmarked separately — this test
//! focuses on how the server holds up under concurrent vote submissions.
//! Delegation proofs are generated after round creation because the round ID
//! includes the chain's actual creation height.
//!
//! Requires:
//! - A freshly initialized benchmark chain, e.g. `make init-benchmark`
//!
//! Run:
//!   HELPER_API_TOKEN=benchmark-helper-token \
//!   STRESS_VOTER_COUNT=100 \
//!     cargo test --release --manifest-path e2e-tests/Cargo.toml \
//!     --test voter_throughput -- --ignored --nocapture
//!
//! Environment variables:
//!   HELPER_API_TOKEN     - helper API token (required for benchmark helper config)
//!   STRESS_VOTER_COUNT   - number of voters to generate (default: 10)
//!   VOTER_CONCURRENCY     - number of concurrent submission workers (default: 50)
//!   VOTER_PHASE_TIMEOUT   - per-phase timeout in seconds (default: 600)
//!   WAVE_SIZE             - voters per share submission wave (default: 10)
//!   WAVE_INTERVAL_MS      - milliseconds between share waves (default: 1000)
//!   SHARE_STALL_TIMEOUT_SECS - fail only if share processing makes no progress
//!                             for this many seconds (default: 1800, 0 = disabled)

use std::collections::HashMap;
use std::sync::atomic::{AtomicUsize, Ordering};
use std::sync::Arc;
use std::time::{Duration, Instant};

use base64::{engine::general_purpose::STANDARD as B64, Engine};
use e2e_tests::api::{
    broadcast_cosmos_msg, commitment_tree_latest, commitment_tree_next_index,
    default_cosmos_tx_config, get_all_validator_operator_addresses, get_helper_queue_status,
    get_round_ea_pk, import_first_vote_manager_key, post_helper_json, post_json,
    wait_for_create_round_id, wait_for_round_status, CosmosTxConfig, HelperQueueStatus,
    FIRST_VOTE_MANAGER_KEY_NAME, SESSION_STATUS_ACTIVE,
};
use e2e_tests::metrics::{self, MetricsCollector, Sample};
use e2e_tests::payloads::{
    self, coordinator_action_proposal_payload, create_voting_session_payload,
    DelegationBundlePayload,
};
use e2e_tests::setup::{
    ensure_pallas_key_registered, prepare_multi_delegation_bundles, VoteProofDelegationData,
};
use ff::{Field, PrimeField};
use group::GroupEncoding;
use orchard::keys::SpendingKey;
use pasta_curves::pallas;
use rand::rngs::OsRng;
use vote_commitment_tree::MemoryTreeServer;
use voting_circuits::{vote_proof::build_vote_proof_from_delegation, VOTE_COMM_TREE_DEPTH};

// ---------------------------------------------------------------------------
// Round-bound voter inputs
// ---------------------------------------------------------------------------

struct CastVoteInput {
    sk: SpendingKey,
    van_comm_rand: pallas::Base,
    total_note_value: u64,
    tree_position: u32,
    tree_path: [pallas::Base; VOTE_COMM_TREE_DEPTH],
}

struct RoundBoundVoterInputs {
    delegation_payloads: Vec<serde_json::Value>,
    cast_vote_inputs: Vec<CastVoteInput>,
    expected_tree_root_b64: String,
}

fn build_round_bound_voter_inputs(
    round_id: &[u8],
    bundles: Vec<(DelegationBundlePayload, VoteProofDelegationData)>,
) -> RoundBoundVoterInputs {
    let round_id_bytes: [u8; 32] = round_id.try_into().expect("round_id must be 32 bytes");
    let mut tree = MemoryTreeServer::empty();
    for (_, vote_data) in &bundles {
        assert_eq!(
            vote_data.vote_round_id.to_repr(),
            round_id_bytes,
            "delegation proof data must use the emitted round_id"
        );
        tree.append(vote_data.van_comm).expect("tree append");
    }
    tree.checkpoint(1).expect("checkpoint");

    let expected_tree_root_b64 = B64.encode(tree.root().to_repr());
    let mut delegation_payloads = Vec::with_capacity(bundles.len());
    let mut cast_vote_inputs = Vec::with_capacity(bundles.len());

    for (i, (payload, vote_data)) in bundles.into_iter().enumerate() {
        let path = tree
            .path(i as u64, 1)
            .unwrap_or_else(|| panic!("no path for position {i}"));

        delegation_payloads.push(payloads::delegate_vote_payload(&round_id_bytes, &payload));
        cast_vote_inputs.push(CastVoteInput {
            sk: vote_data.sk,
            van_comm_rand: vote_data.van_comm_rand,
            total_note_value: vote_data.total_note_value,
            tree_position: i as u32,
            tree_path: path.auth_path().map(|h| h.inner()),
        });
    }

    RoundBoundVoterInputs {
        delegation_payloads,
        cast_vote_inputs,
        expected_tree_root_b64,
    }
}

fn voter_count() -> usize {
    let count = std::env::var("STRESS_VOTER_COUNT")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(10);
    assert!(count > 0, "STRESS_VOTER_COUNT must be greater than zero");
    count
}

fn concurrency() -> usize {
    std::env::var("VOTER_CONCURRENCY")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(50)
}

fn phase_timeout() -> Duration {
    let secs: u64 = std::env::var("VOTER_PHASE_TIMEOUT")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(600);
    Duration::from_secs(secs)
}

fn wave_size() -> usize {
    std::env::var("WAVE_SIZE")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(10)
}

fn wave_interval() -> Duration {
    let ms: u64 = std::env::var("WAVE_INTERVAL_MS")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(1000);
    Duration::from_millis(ms)
}

fn share_stall_timeout() -> Option<Duration> {
    let secs: u64 = std::env::var("SHARE_STALL_TIMEOUT_SECS")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(1800);
    if secs == 0 {
        None
    } else {
        Some(Duration::from_secs(secs))
    }
}

fn min_successes(total: usize) -> usize {
    if total == 0 {
        0
    } else {
        (total * 95).div_ceil(100)
    }
}

// ---------------------------------------------------------------------------
// Submission result tracking
// ---------------------------------------------------------------------------

struct SubmitResult {
    succeeded: usize,
    #[allow(dead_code)]
    tx_hashes: Vec<(usize, Option<String>)>,
}

/// Submit payloads concurrently to the given API path.
/// Returns success count and per-voter tx_hash for position resolution.
fn submit_concurrent(
    mut payloads: Vec<(usize, serde_json::Value)>,
    path: &str,
    phase_name: &str,
    collector: &Arc<MetricsCollector>,
    concurrency: usize,
) -> SubmitResult {
    let total = payloads.len();
    payloads.reverse();
    let queue = Arc::new(std::sync::Mutex::new(payloads));
    let succeeded = Arc::new(AtomicUsize::new(0));
    let submitted = Arc::new(AtomicUsize::new(0));
    let results = Arc::new(std::sync::Mutex::new(Vec::<(usize, Option<String>)>::new()));

    let handles: Vec<_> = (0..concurrency)
        .map(|_worker| {
            let queue = Arc::clone(&queue);
            let succeeded = Arc::clone(&succeeded);
            let submitted = Arc::clone(&submitted);
            let collector = Arc::clone(collector);
            let results = Arc::clone(&results);
            let path = path.to_string();
            let phase = phase_name.to_string();

            std::thread::spawn(move || loop {
                let item = {
                    let mut q = queue.lock().unwrap();
                    q.pop()
                };
                let (idx, payload) = match item {
                    Some(i) => i,
                    None => break,
                };

                let start = Instant::now();
                let result = post_json(&path, &payload);
                let latency = start.elapsed();

                let (http_status, success, tx_hash) = match result {
                    Ok((status, json)) => {
                        let code = json.get("code").and_then(|c| c.as_i64()).unwrap_or(-1);
                        let hash = json
                            .get("tx_hash")
                            .and_then(|h| h.as_str())
                            .map(|s| s.to_string());
                        if code != 0 {
                            let log_msg = json.get("log").and_then(|l| l.as_str()).unwrap_or("");
                            eprintln!("[{phase}] voter {idx} FAILED code={code}: {log_msg}");
                        }
                        (status, status == 200 && code == 0, hash)
                    }
                    Err(_) => (0, false, None),
                };

                collector.record(Sample {
                    phase: phase.clone(),
                    timestamp: start,
                    latency,
                    http_status,
                    success,
                });

                if success {
                    succeeded.fetch_add(1, Ordering::Relaxed);
                }

                results.lock().unwrap().push((idx, tx_hash));

                let done = submitted.fetch_add(1, Ordering::Relaxed) + 1;
                if done % 100 == 0 || done == total {
                    let ok = succeeded.load(Ordering::Relaxed);
                    eprintln!(
                        "[{phase}] {done}/{total} submitted ({ok} succeeded), latency={:.0}ms",
                        latency.as_secs_f64() * 1000.0
                    );
                }
            })
        })
        .collect();

    for h in handles {
        h.join().expect("worker thread panicked");
    }

    let mut tx_hashes = Arc::try_unwrap(results).unwrap().into_inner().unwrap();
    tx_hashes.sort_by_key(|(idx, _)| *idx);

    SubmitResult {
        succeeded: succeeded.load(Ordering::Relaxed),
        tx_hashes,
    }
}

/// Wait for the commitment tree to reach a target next_index.
fn wait_for_tree_size(round_id: &str, target: u64, timeout: Duration) {
    let deadline = Instant::now() + timeout;
    let mut last_size = 0u64;
    while Instant::now() < deadline {
        if let Some(next) = commitment_tree_next_index(round_id) {
            if next >= target {
                eprintln!("[tree] reached size {} (target: {})", next, target);
                return;
            }
            if next != last_size {
                eprintln!(
                    "[tree] size {} / {} ({:.1}%)",
                    next,
                    target,
                    next as f64 / target as f64 * 100.0
                );
                last_size = next;
            }
        }
        std::thread::sleep(Duration::from_secs(3));
    }
    let actual = commitment_tree_next_index(round_id).unwrap_or(0);
    panic!(
        "tree never reached size {} (got {} after {:.0}s)",
        target,
        actual,
        timeout.as_secs_f64()
    );
}

/// Runtime result of generating one cast-vote proof.
struct CastVoteBundle {
    payload: serde_json::Value,
    share_payloads: Vec<serde_json::Value>,
}

/// Generate a real cast-vote proof + share payloads for one voter at runtime.
fn generate_cast_vote(
    input: &CastVoteInput,
    round_id: &pallas::Base,
    anchor_height: u32,
    ea_pk: pallas::Affine,
) -> CastVoteBundle {
    let alpha_v = pallas::Scalar::random(&mut OsRng);

    let bundle = build_vote_proof_from_delegation(
        &input.sk,
        1,
        input.total_note_value,
        input.van_comm_rand,
        *round_id,
        input.tree_path,
        input.tree_position,
        anchor_height,
        1,
        1,
        ea_pk,
        alpha_v,
        voting_circuits::MAX_PROPOSAL_AUTHORITY,
        false,
    )
    .expect("cast-vote proof generation failed");

    let ask = orchard::keys::SpendAuthorizingKey::from(&input.sk);
    let rsk = ask.randomize(&alpha_v);
    let sighash = {
        let mut canonical = Vec::new();
        canonical.extend_from_slice(b"SVOTE_CAST_VOTE_SIGHASH_V0");
        let mut buf32 = [0u8; 32];
        let vr = round_id.to_repr();
        buf32.copy_from_slice(&vr);
        canonical.extend_from_slice(&buf32);
        canonical.extend_from_slice(&bundle.r_vpk_bytes);
        buf32 = [0u8; 32];
        let vn = bundle.instance.van_nullifier.to_repr();
        buf32.copy_from_slice(&vn);
        canonical.extend_from_slice(&buf32);
        buf32 = [0u8; 32];
        let van_new = bundle.instance.vote_authority_note_new.to_repr();
        buf32.copy_from_slice(&van_new);
        canonical.extend_from_slice(&buf32);
        buf32 = [0u8; 32];
        let vc = bundle.instance.vote_commitment.to_repr();
        buf32.copy_from_slice(&vc);
        canonical.extend_from_slice(&buf32);
        let mut pid_buf = [0u8; 32];
        pid_buf[..4].copy_from_slice(&1u32.to_le_bytes());
        canonical.extend_from_slice(&pid_buf);
        let mut ah_buf = [0u8; 32];
        ah_buf[..8].copy_from_slice(&(anchor_height as u64).to_le_bytes());
        canonical.extend_from_slice(&ah_buf);
        let h = blake2b_simd::Params::new().hash_length(32).hash(&canonical);
        let mut out = [0u8; 32];
        out.copy_from_slice(h.as_bytes());
        out
    };
    let sig = rsk.sign(&mut OsRng, &sighash);
    let sig_bytes: [u8; 64] = (&sig).into();

    let payload = payloads::cast_vote_payload_real(
        &round_id.to_repr(),
        anchor_height,
        &bundle.instance.van_nullifier.to_repr(),
        &bundle.instance.vote_authority_note_new.to_repr(),
        &bundle.instance.vote_commitment.to_repr(),
        1,
        &bundle.proof,
        &bundle.r_vpk_bytes,
        &sig_bytes,
    );

    let round_id_hex = hex::encode(round_id.to_repr());
    let shares_hash_b64 = B64.encode(bundle.shares_hash.to_repr());
    let share_payloads: Vec<serde_json::Value> = (0..16u32)
        .map(|share_idx| {
            let es = &bundle.encrypted_shares[share_idx as usize];
            serde_json::json!({
                "shares_hash": shares_hash_b64,
                "proposal_id": 1,
                "vote_decision": 1,
                "enc_share": {
                    "c1": B64.encode(&es.c1),
                    "c2": B64.encode(&es.c2),
                    "share_index": share_idx,
                },
                "tree_position": 0, // filled at runtime after position resolution
                "vote_round_id": round_id_hex,
                "share_comms": bundle.share_comms.iter().map(|c| B64.encode(c.to_repr())).collect::<Vec<_>>(),
                "primary_blind": B64.encode(bundle.share_blinds[share_idx as usize].to_repr()),
            })
        })
        .collect();

    CastVoteBundle {
        payload,
        share_payloads,
    }
}

fn set_rehearsal_ballot(body: &mut serde_json::Value) {
    use serde::Serialize;
    use sha2::{Digest, Sha256};

    // Field order is part of the wallet's proposal hash. Serialize the same
    // typed ballot for the hash and the transaction, before creating the round.
    #[derive(Serialize)]
    struct OptionLabel {
        index: u32,
        label: &'static str,
    }
    #[derive(Serialize)]
    struct Proposal {
        id: u32,
        title: &'static str,
        description: &'static str,
        options: [OptionLabel; 2],
    }

    let proposals = [Proposal {
        id: 1,
        title: "Proposal A",
        description: "First proposal",
        options: [
            OptionLabel {
                index: 0,
                label: "Support",
            },
            OptionLabel {
                index: 1,
                label: "Oppose",
            },
        ],
    }];
    let digest = Sha256::digest(serde_json::to_vec(&proposals).unwrap());
    body["proposals_hash"] = serde_json::json!(B64.encode(digest));
    body["proposals"] = serde_json::json!(proposals);
}

#[test]
fn rehearsal_ballot_matches_wallet_proposal_hash() {
    let mut body = serde_json::json!({});
    set_rehearsal_ballot(&mut body);
    // Independently computed with the voting UI's JSON.stringify encoding.
    assert_eq!(
        body["proposals_hash"],
        "cf1rxbVFrArr6kr38ImlifA25OsIbhBAvKKe5oulT34="
    );
}

#[test]
#[ignore = "requires running chain + helper server"]
fn voter_throughput_stress() {
    let count = voter_count();
    let workers = concurrency();
    let timeout = phase_timeout();
    let w_interval = wave_interval();
    let share_stall = share_stall_timeout();
    let w_size = wave_size();

    eprintln!("\n=== Voter Throughput Stress Test (Full Pipeline) ===");
    eprintln!("  Voters:          {count}");
    eprintln!(
        "  Wave size:       {w_size} voters ({} shares)",
        w_size * 16
    );
    eprintln!("  Wave interval:   {}ms", w_interval.as_millis());
    eprintln!("  Phase timeout:   {:.0}s", timeout.as_secs_f64());
    eprintln!(
        "  Share stall:     {}",
        share_stall
            .map(|d| format!("{}s", d.as_secs()))
            .unwrap_or_else(|| "disabled".to_string())
    );

    // -----------------------------------------------------------------------
    // Prepare round-independent witnesses
    // -----------------------------------------------------------------------
    eprintln!("\n--- Setup: preparing {count} delegation witnesses ---");
    let delegation_witness_prep_start = Instant::now();
    let (prepared_bundles, mut round_fields) =
        prepare_multi_delegation_bundles(count).expect("prepare delegation witnesses");
    let rehearse = std::env::var("SVOTE_CHAIN_ID").as_deref() == Ok("early-close-regtest-1");
    if rehearse {
        assert_eq!(count, 17, "one immediate voter and sixteen delayed voters");
        round_fields.vote_end_time = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .unwrap()
            .as_secs()
            + 86400;
    }
    let original_end = round_fields.vote_end_time;
    let delegation_witness_prep_elapsed = delegation_witness_prep_start.elapsed();
    eprintln!(
        "Prepared {count} delegation witnesses in {:.1}s",
        delegation_witness_prep_elapsed.as_secs_f64()
    );

    // -----------------------------------------------------------------------
    // Create the round and bind delegation proofs to its emitted ID
    // -----------------------------------------------------------------------
    eprintln!("\n--- Setup: creating voting round on-chain ---");
    ensure_pallas_key_registered();

    let config = default_cosmos_tx_config();
    let vote_manager_address = import_first_vote_manager_key(&config.home_dir);

    let (mut body, _, _) =
        create_voting_session_payload(&vote_manager_address, 600, Some(round_fields));
    if rehearse {
        body["title"] = serde_json::json!("Regtest early closure");
        body["description"] = serde_json::json!("Verify delivery of scheduled shares.");
        set_rehearsal_ballot(&mut body);
    }
    body = coordinator_action_proposal_payload(
        &vote_manager_address,
        body,
        "/svote.v1.MsgCreateVotingSession",
    );

    let vm_config = CosmosTxConfig {
        key_name: FIRST_VOTE_MANAGER_KEY_NAME.to_string(),
        home_dir: config.home_dir.clone(),
        chain_id: config.chain_id.clone(),
        node_url: config.node_url.clone(),
    };
    let (status, json) =
        broadcast_cosmos_msg(&body, &vm_config).expect("broadcast create-voting-session");
    let code = json.get("code").and_then(|c| c.as_i64()).unwrap_or(-1);
    assert!(
        status == 200 && code == 0,
        "create session failed: status={status}, code={code}, log={:?}",
        json.get("log")
    );

    let round_id_hex = wait_for_create_round_id(&json).expect("create tx should emit round_id");
    let round_id = hex::decode(&round_id_hex).expect("round_id should be hex");
    let round_id_fp: pallas::Base = {
        let bytes: [u8; 32] = round_id
            .as_slice()
            .try_into()
            .expect("round_id must be 32 bytes");
        Option::from(pallas::Base::from_repr(bytes)).expect("round_id must be a Pallas base")
    };

    eprintln!("Building {count} delegation proofs for emitted round ID {round_id_hex}...");
    let delegation_proof_start = Instant::now();
    let bundles = prepared_bundles
        .build_for_round_id(&round_id)
        .expect("build delegation proofs for emitted round_id");
    let delegation_proof_elapsed = delegation_proof_start.elapsed();
    eprintln!(
        "Built {count} round-bound delegation proofs in {:.1}s",
        delegation_proof_elapsed.as_secs_f64()
    );

    let RoundBoundVoterInputs {
        delegation_payloads,
        cast_vote_inputs: cv_inputs,
        expected_tree_root_b64,
    } = build_round_bound_voter_inputs(&round_id, bundles);

    eprintln!("Waiting for round {} to become ACTIVE...", &round_id_hex);
    wait_for_round_status(&round_id_hex, SESSION_STATUS_ACTIVE, 90_000, 2_000)
        .expect("round should become ACTIVE");
    eprintln!("Round ACTIVE");

    let overall_start = Instant::now();
    let collector = Arc::new(MetricsCollector::new());
    let pre_blast_index =
        commitment_tree_next_index(&round_id_hex).expect("query initial tree size");
    assert_eq!(
        pre_blast_index, 0,
        "voter_throughput requires a fresh chain with an empty commitment tree, got next_index={pre_blast_index}"
    );

    // -----------------------------------------------------------------------
    // Phase 1: Delegations (sequential to preserve tree ordering)
    // -----------------------------------------------------------------------
    eprintln!(
        "\n--- Phase 1: Submitting {} delegations (sequential for tree ordering) ---",
        count
    );
    let phase1_submit_start = Instant::now();

    let deleg_payloads: Vec<(usize, serde_json::Value)> =
        delegation_payloads.into_iter().enumerate().collect();

    let deleg_result = submit_concurrent(
        deleg_payloads,
        "/shielded-vote/v1/delegate-vote",
        "delegation",
        &collector,
        1, // sequential: preserve the generated tree leaf ordering
    );
    let deleg_ok = deleg_result.succeeded;
    let phase1_submit_elapsed = phase1_submit_start.elapsed();
    eprintln!(
        "Phase 1 submit: {deleg_ok}/{count} delegations in {:.1}s",
        phase1_submit_elapsed.as_secs_f64()
    );

    let expected_after_deleg = count as u64;
    wait_for_tree_size(&round_id_hex, expected_after_deleg, timeout);

    // -----------------------------------------------------------------------
    // Phase 2: Verify tree + generate cast-vote proofs with real anchor height
    // -----------------------------------------------------------------------
    eprintln!("\n--- Phase 2: Verifying tree state + generating cast-vote proofs ---");
    std::thread::sleep(Duration::from_secs(6));
    let (on_chain_height, on_chain_root, tree_size) =
        commitment_tree_latest(&round_id_hex).expect("query tree latest");
    eprintln!(
        "Tree next_index: {} (expected: {}), height: {}, root: {}",
        tree_size,
        expected_after_deleg,
        on_chain_height,
        &on_chain_root[..20]
    );
    assert_eq!(
        tree_size, expected_after_deleg,
        "tree size {} did not match expected {} on fresh chain",
        tree_size, expected_after_deleg
    );
    assert_eq!(
        on_chain_root, expected_tree_root_b64,
        "on-chain tree root after delegations did not match generated inputs"
    );

    let ea_pk_bytes =
        get_round_ea_pk(&round_id_hex).expect("ACTIVE round should have ea_pk from ceremony");
    let ea_pk_arr: [u8; 32] = ea_pk_bytes.try_into().expect("ea_pk must be 32 bytes");
    let ea_pk: pallas::Affine =
        Option::from(pallas::Affine::from_bytes(&ea_pk_arr)).expect("ea_pk decompression");
    eprintln!("EA public key from round: {}", hex::encode(&ea_pk_arr));

    let anchor_height = on_chain_height as u32;
    let proof_threads: usize = std::env::var("PROOF_GEN_THREADS")
        .ok()
        .and_then(|s| s.parse().ok())
        .unwrap_or(4);
    eprintln!(
        "Generating {} cast-vote proofs with anchor_height={}, threads={}...",
        count, anchor_height, proof_threads
    );
    let phase2_proof_start = Instant::now();

    let completed = Arc::new(AtomicUsize::new(0));
    let total_proofs = count;
    let mut cv_bundles: Vec<(usize, CastVoteBundle)> = Vec::with_capacity(count);
    let mut remaining: Vec<(usize, CastVoteInput)> = cv_inputs.into_iter().enumerate().collect();

    while !remaining.is_empty() {
        let chunk_size = proof_threads.min(remaining.len());
        let chunk: Vec<(usize, CastVoteInput)> = remaining.drain(..chunk_size).collect();
        let handles: Vec<_> = chunk
            .into_iter()
            .map(|(idx, input)| {
                let round_id_fp = round_id_fp;
                let ea_pk = ea_pk;
                let completed = Arc::clone(&completed);
                std::thread::spawn(move || {
                    let bundle = generate_cast_vote(&input, &round_id_fp, anchor_height, ea_pk);
                    let done = completed.fetch_add(1, Ordering::Relaxed) + 1;
                    if done % 10 == 0 || done == total_proofs {
                        eprintln!("[cast-vote-gen] {done}/{total_proofs} proofs complete");
                    }
                    (idx, bundle)
                })
            })
            .collect();
        for h in handles {
            cv_bundles.push(h.join().expect("proof gen thread panicked"));
        }
    }
    cv_bundles.sort_by_key(|(idx, _)| *idx);
    let phase2_proof_elapsed = phase2_proof_start.elapsed();
    eprintln!(
        "Phase 2 proof gen: {} proofs in {:.1}s ({:.1}s/proof avg)",
        count,
        phase2_proof_elapsed.as_secs_f64(),
        phase2_proof_elapsed.as_secs_f64() / count as f64
    );

    // -----------------------------------------------------------------------
    // Phase 3: Cast-votes (submit all concurrently, wait for on-chain)
    // -----------------------------------------------------------------------
    eprintln!("\n--- Phase 3: Submitting {} cast-votes ---", count);
    let phase3_submit_start = Instant::now();

    let cast_payloads: Vec<(usize, serde_json::Value)> = cv_bundles
        .iter()
        .map(|(idx, b)| (*idx, b.payload.clone()))
        .collect();

    let cast_result = submit_concurrent(
        cast_payloads,
        "/shielded-vote/v1/cast-vote",
        "cast_vote",
        &collector,
        1, // sequential: deterministic tree ordering for position computation
    );
    let cast_ok = cast_result.succeeded;
    if rehearse {
        assert_eq!(cast_ok, count, "every fixture vote must be accepted");
    }
    let phase3_submit_elapsed = phase3_submit_start.elapsed();
    eprintln!(
        "Phase 3 submit: {cast_ok}/{count} cast-votes in {:.1}s",
        phase3_submit_elapsed.as_secs_f64()
    );

    let expected_after_cast = expected_after_deleg + (count as u64) * 2;
    wait_for_tree_size(&round_id_hex, expected_after_cast, timeout);

    // -----------------------------------------------------------------------
    // Phase 3b: Compute tree positions from sequential ordering
    // -----------------------------------------------------------------------
    // Delegations appended van_cmx at positions [0, count).
    // Cast-votes (sequential) append vote_authority_note_new and vote_commitment:
    //   voter i → VAN_new at count+2*i, VC at count+2*i+1
    let positions: HashMap<usize, u64> = (0..count)
        .map(|i| (i, expected_after_deleg + 2 * i as u64 + 1))
        .collect();
    eprintln!(
        "Computed {} deterministic tree positions (sequential cast-vote ordering)",
        positions.len()
    );

    // -----------------------------------------------------------------------
    // Phase 4: Share reveals — wave-based submission to helper server
    // -----------------------------------------------------------------------
    let total_shares_expected = positions.len() * 16;
    eprintln!(
        "\n--- Phase 4: Submitting share payloads ({} voters × 16 = {} shares, wave_size={}) ---",
        positions.len(),
        total_shares_expected,
        w_size
    );
    let phase4_start = Instant::now();

    let mut voters_with_positions: Vec<(usize, u64)> = positions.into_iter().collect();
    voters_with_positions.sort_by_key(|(idx, _)| *idx);

    let bundle_map: HashMap<usize, &CastVoteBundle> =
        cv_bundles.iter().map(|(idx, b)| (*idx, b)).collect();

    let mut total_enqueued = 0usize;
    let mut wave_num = 0usize;
    let mut wave_timings: Vec<(usize, Duration, usize)> = Vec::new();

    for wave_voters in voters_with_positions.chunks(w_size) {
        wave_num += 1;
        let wave_start = Instant::now();

        let mut wave_payloads = Vec::new();
        for (voter_idx, vc_position) in wave_voters {
            if let Some(bundle) = bundle_map.get(voter_idx) {
                for mut share_payload in bundle.share_payloads.clone() {
                    share_payload["tree_position"] = serde_json::json!(*vc_position);
                    if rehearse && *voter_idx != 0 {
                        let scheduled = original_end - 43200 + *vc_position;
                        share_payload["submit_at"] = serde_json::json!(scheduled);
                    }
                    wave_payloads.push(share_payload);
                }
            }
        }

        let wave_count = wave_payloads.len();
        let wave_ok;
        let wave_fail;

        let queue = Arc::new(std::sync::Mutex::new(wave_payloads));
        let wave_succeeded = Arc::new(AtomicUsize::new(0));
        let share_err_logged = Arc::new(AtomicUsize::new(0));

        let handles: Vec<_> = (0..workers.min(wave_count))
            .map(|_| {
                let queue = Arc::clone(&queue);
                let wave_succeeded = Arc::clone(&wave_succeeded);
                let share_err_logged = Arc::clone(&share_err_logged);
                let collector = Arc::clone(&collector);
                std::thread::spawn(move || loop {
                    let payload = {
                        let mut q = queue.lock().unwrap();
                        q.pop()
                    };
                    let payload = match payload {
                        Some(p) => p,
                        None => break,
                    };

                    let start = Instant::now();
                    let mut http_status = 0u16;
                    let mut success = false;
                    for retry in 0..3u32 {
                        if retry > 0 {
                            std::thread::sleep(Duration::from_millis(500 * retry as u64));
                        }
                        match post_helper_json("/shielded-vote/v1/shares", &payload) {
                            Ok((status, ref json)) => {
                                http_status = status;
                                if status == 200 {
                                    success = true;
                                    break;
                                }
                                let logged = share_err_logged.fetch_add(1, Ordering::Relaxed);
                                if logged < 5 {
                                    eprintln!(
                                        "[share] HTTP {} (attempt {}): {:?}",
                                        status,
                                        retry + 1,
                                        json
                                    );
                                }
                            }
                            Err(ref e) => {
                                let logged = share_err_logged.fetch_add(1, Ordering::Relaxed);
                                if logged < 5 {
                                    eprintln!("[share] error (attempt {}): {}", retry + 1, e);
                                }
                            }
                        }
                    }
                    let latency = start.elapsed();

                    collector.record(Sample {
                        phase: "share_enqueue".to_string(),
                        timestamp: start,
                        latency,
                        http_status,
                        success,
                    });

                    if success {
                        wave_succeeded.fetch_add(1, Ordering::Relaxed);
                    }
                })
            })
            .collect();

        for h in handles {
            h.join().expect("share worker panicked");
        }

        wave_ok = wave_succeeded.load(Ordering::Relaxed);
        wave_fail = wave_count - wave_ok;
        total_enqueued += wave_ok;
        let wave_elapsed = wave_start.elapsed();
        wave_timings.push((wave_num, wave_elapsed, wave_ok));

        eprintln!(
            "[wave {wave_num}] {wave_ok}/{wave_count} shares enqueued in {:.1}s ({wave_fail} failed)",
            wave_elapsed.as_secs_f64()
        );

        if !wave_voters.is_empty() && voters_with_positions.chunks(w_size).nth(wave_num).is_some() {
            std::thread::sleep(w_interval);
        }
    }

    let phase4_elapsed = phase4_start.elapsed();
    eprintln!(
        "Phase 4 complete: {total_enqueued}/{total_shares_expected} shares enqueued in {wave_num} waves ({:.1}s)",
        phase4_elapsed.as_secs_f64()
    );
    assert!(
        total_enqueued > 0,
        "helper accepted zero shares; aborting before long share-processing wait"
    );

    // -----------------------------------------------------------------------
    // Leave the queue to the upgrade rehearsal, which checks the final tally.
    if rehearse {
        assert_eq!(total_enqueued, 272);
        return;
    }
    // Phase 5: Monitor helper processing
    // -----------------------------------------------------------------------
    eprintln!("\n--- Phase 5: Monitoring share processing ---");
    let phase5_start = Instant::now();
    let mut last_queue_status = HelperQueueStatus::default();
    let mut last_terminal_count = 0u64;
    let mut last_progress_time = Instant::now();
    let mut last_log_time = Instant::now();
    let final_queue_status: HelperQueueStatus;

    loop {
        if let Some(status) = get_helper_queue_status(&round_id_hex) {
            let terminal = status.submitted + status.failed;
            if terminal > last_terminal_count {
                last_terminal_count = terminal;
                last_progress_time = Instant::now();
            }

            if status.submitted != last_queue_status.submitted
                || status.failed != last_queue_status.failed
                || status.pending != last_queue_status.pending
                || status.ready != last_queue_status.ready
                || status.not_yet_due != last_queue_status.not_yet_due
                || status.processing != last_queue_status.processing
                || last_log_time.elapsed() > Duration::from_secs(30)
            {
                let elapsed = phase5_start.elapsed();
                let rate = if elapsed.as_secs_f64() > 0.0 {
                    status.submitted as f64 / elapsed.as_secs_f64()
                } else {
                    0.0
                };
                eprintln!(
                    "[shares] terminal {terminal}/{total_enqueued} (submitted={}, failed={}, ready={}, not_yet_due={}, processing={}, pending_total={}) ({:.1} submitted/sec, {:.0}s elapsed)",
                    status.submitted,
                    status.failed,
                    status.ready,
                    status.not_yet_due,
                    status.processing,
                    status.pending,
                    rate,
                    elapsed.as_secs_f64()
                );
                last_log_time = Instant::now();
            }

            last_queue_status = status;
            if terminal >= total_enqueued as u64 {
                eprintln!(
                    "[shares] all queued shares reached terminal state in {:.1}s (submitted={}, failed={})",
                    phase5_start.elapsed().as_secs_f64(),
                    last_queue_status.submitted,
                    last_queue_status.failed
                );
                final_queue_status = last_queue_status.clone();
                break;
            }
        } else if last_log_time.elapsed() > Duration::from_secs(30) {
            eprintln!("[shares] queue-status unavailable; retrying...");
            last_log_time = Instant::now();
        }

        if let Some(stall_timeout) = share_stall {
            if last_progress_time.elapsed() > stall_timeout {
                panic!(
                    "share processing stalled for {:.0}s with submitted={}, failed={}, ready={}, not_yet_due={}, processing={}, pending_total={} (target terminal count={})",
                    last_progress_time.elapsed().as_secs_f64(),
                    last_queue_status.submitted,
                    last_queue_status.failed,
                    last_queue_status.ready,
                    last_queue_status.not_yet_due,
                    last_queue_status.processing,
                    last_queue_status.pending,
                    total_enqueued
                );
            }
        }

        std::thread::sleep(Duration::from_secs(5));
    }

    let phase5_elapsed = phase5_start.elapsed();
    let final_share_count = final_queue_status.submitted;
    let final_failed_share_count = final_queue_status.failed;

    // -----------------------------------------------------------------------
    // Final verification
    // -----------------------------------------------------------------------
    eprintln!("\n--- Final verification ---");
    let validators = get_all_validator_operator_addresses().unwrap_or_default();
    let final_tree_size = commitment_tree_next_index(&round_id_hex).unwrap_or(0);
    let overall_elapsed = overall_start.elapsed();

    // -----------------------------------------------------------------------
    // Comprehensive report
    // -----------------------------------------------------------------------
    let all_samples = collector.snapshot();
    let total_wall = collector.wall_time();
    let agg = metrics::compute_aggregate(&all_samples, total_wall);

    let artifacts_dir = std::path::PathBuf::from("artifacts/voter-throughput");
    let _ = metrics::write_report(&agg, &artifacts_dir);

    fn fmt_dur(secs: f64) -> String {
        if secs >= 60.0 {
            format!("{:.1}m", secs / 60.0)
        } else {
            format!("{:.1}s", secs)
        }
    }

    let sep = "═══════════════════════════════════════════════════════════════════";
    eprintln!("\n{sep}");
    eprintln!(
        "  STRESS TEST REPORT: {} VOTERS (real ZKP #1/#2/#3, server load)",
        count
    );
    eprintln!("{sep}");

    eprintln!("\n  Configuration");
    eprintln!("  ─────────────────────────────────────────────────────────────");
    eprintln!("  Voters:              {}", count);
    eprintln!(
        "  Validators:          {} ({})",
        validators.len(),
        validators.join(", ")
    );
    eprintln!(
        "  Tree leaves:         {} (n + 2n cast-vote leaves)",
        final_tree_size
    );
    eprintln!("  ZKP mode:            REAL Halo2 (K=12 deleg, K=11 cast-vote, K=10 share-reveal)");
    eprintln!(
        "  Share arrival:       {} voters every {}ms",
        w_size,
        w_interval.as_millis()
    );
    eprintln!(
        "  Chain:               live CometBFT ({} validator{})",
        validators.len(),
        if validators.len() != 1 { "s" } else { "" }
    );

    let server_active_time = phase1_submit_elapsed.as_secs_f64()
        + phase3_submit_elapsed.as_secs_f64()
        + phase5_elapsed.as_secs_f64();
    let per_share_ms = if final_share_count > 0 {
        phase5_elapsed.as_secs_f64() * 1000.0 / final_share_count as f64
    } else {
        0.0
    };

    eprintln!("\n  Server Load Timings (what the chain actually processes)");
    eprintln!("  ─────────────────────────────────────────────────────────────");
    eprintln!("  {:46} {:>10} {:>10}", "Phase", "Duration", "tx/s");
    eprintln!("  {:46} {:>10} {:>10}", "─────", "────────", "────");
    eprintln!(
        "  {:46} {:>10} {:>9.0}",
        format!(
            "1. Submit {} delegations (ZKP #1 verify, {} ok)",
            count, deleg_ok
        ),
        fmt_dur(phase1_submit_elapsed.as_secs_f64()),
        deleg_ok as f64 / phase1_submit_elapsed.as_secs_f64()
    );
    eprintln!(
        "  {:46} {:>10} {:>9.0}",
        format!(
            "2. Submit {} cast-votes (ZKP #2 verify, {} ok)",
            count, cast_ok
        ),
        fmt_dur(phase3_submit_elapsed.as_secs_f64()),
        cast_ok as f64 / phase3_submit_elapsed.as_secs_f64()
    );
    eprintln!(
        "  {:46} {:>10} {:>9.1}",
        format!(
            "3. ZKP #3 gen + submit ({}/{} shares)",
            final_share_count, total_shares_expected
        ),
        fmt_dur(phase5_elapsed.as_secs_f64()),
        final_share_count as f64 / phase5_elapsed.as_secs_f64()
    );
    eprintln!(
        "  {:46} {:>7.0}ms {:>10}",
        "   └ per share (ZKP #3 prove + verify + tx)", per_share_ms, "—"
    );
    eprintln!(
        "  {:46} {:>10} {:>10}",
        "SERVER ACTIVE TIME",
        fmt_dur(server_active_time),
        "—"
    );
    eprintln!(
        "  {:46} {:>10} {:>10}",
        "WALL CLOCK (incl. ZKP #2 generation)",
        fmt_dur(overall_elapsed.as_secs_f64()),
        "—"
    );

    eprintln!("\n  Client-Side Prep (not server load)");
    eprintln!("  ─────────────────────────────────────────────────────────────");
    eprintln!(
        "  ZKP #1 witnesses:    {} prepared in {}",
        count,
        fmt_dur(delegation_witness_prep_elapsed.as_secs_f64())
    );
    eprintln!(
        "  ZKP #1 proofs:       {} generated for emitted round ID in {} (K=12)",
        count,
        fmt_dur(delegation_proof_elapsed.as_secs_f64())
    );
    eprintln!(
        "  ZKP #2 proofs:       {} generated at runtime in {} ({:.1}s/proof avg, K=11)",
        count,
        fmt_dur(phase2_proof_elapsed.as_secs_f64()),
        phase2_proof_elapsed.as_secs_f64() / count as f64
    );

    eprintln!("\n  Per-Tx Latency (HTTP → CheckTx → ZKP verify → response)");
    eprintln!("  ─────────────────────────────────────────────────────────────");
    eprintln!(
        "  {:15} {:>8} {:>8} {:>8} {:>8} {:>8} {:>8}  {}",
        "Phase", "ok/total", "p50", "p95", "p99", "max", "min", "ZKP"
    );
    eprintln!(
        "  {:15} {:>8} {:>8} {:>8} {:>8} {:>8} {:>8}  {}",
        "─────", "────────", "───", "───", "───", "───", "───", "───"
    );
    let zkp_labels = ["#1 K=12", "#2 K=11", "—"];
    for (i, p) in agg.phases.iter().enumerate() {
        let zkp = zkp_labels.get(i).unwrap_or(&"—");
        eprintln!(
            "  {:15} {:>4}/{:<4} {:>6.0}ms {:>6.0}ms {:>6.0}ms {:>6.0}ms {:>6.0}ms  {}",
            p.phase,
            p.succeeded,
            p.total_submitted,
            p.latency_p50_ms,
            p.latency_p95_ms,
            p.latency_p99_ms,
            p.latency_max_ms,
            p.latency_min_ms,
            zkp
        );
    }

    eprintln!("\n  Success Rates");
    eprintln!("  ─────────────────────────────────────────────────────────────");
    for p in &agg.phases {
        let pct = p.success_rate * 100.0;
        let symbol = if pct >= 95.0 { "✓" } else { "✗" };
        eprintln!(
            "  {}: {}/{} ({:.1}%) {}",
            p.phase, p.succeeded, p.total_submitted, pct, symbol
        );
    }

    eprintln!("\n  Share Processing Detail (ZKP #3, K=10)");
    eprintln!("  ─────────────────────────────────────────────────────────────");
    eprintln!("  Shares enqueued:     {}", total_shares_expected);
    eprintln!(
        "  Shares processed:    {} (ZKP #3 generated + verified on-chain)",
        final_share_count
    );
    eprintln!("  Shares failed:       {}", final_failed_share_count);
    eprintln!(
        "  Throughput:          {:.2} shares/sec",
        if phase5_elapsed.as_secs_f64() > 0.0 {
            final_share_count as f64 / phase5_elapsed.as_secs_f64()
        } else {
            0.0
        }
    );
    eprintln!(
        "  Per-share cost:      {:.0}ms (ZKP #3 prove + MsgRevealShare verify + tx)",
        per_share_ms
    );
    eprintln!("  Concurrent provers:  16 (max_concurrent_proofs_v3)");
    eprintln!(
        "  Arrival pattern:     {} voters every {}ms ({} waves)",
        w_size,
        w_interval.as_millis(),
        wave_num
    );

    eprintln!("\n  Tree Verification");
    eprintln!("  ─────────────────────────────────────────────────────────────");
    eprintln!("  Final tree size:     {}", final_tree_size);
    eprintln!("  Expected tree size:  {}", expected_after_cast);
    eprintln!(
        "  Match:               {}",
        if final_tree_size == expected_after_cast {
            "✓"
        } else {
            "✗"
        }
    );

    eprintln!("\n{sep}");
    let min_voter_successes = min_successes(count);
    let min_share_enqueue_successes = min_successes(total_shares_expected);
    let min_share_submit_successes = min_successes(total_enqueued);
    let pass = deleg_ok >= min_voter_successes
        && cast_ok >= min_voter_successes
        && total_enqueued >= min_share_enqueue_successes
        && final_share_count as usize >= min_share_submit_successes
        && final_tree_size == expected_after_cast;
    eprintln!(
        "  {}: {} voters, real ZKP #1/#2/#3, multi-validator",
        if pass { "PASSED" } else { "FAILED" },
        count
    );
    eprintln!("{sep}");

    assert!(
        deleg_ok >= min_voter_successes,
        "delegation success rate {}/{} < 95%",
        deleg_ok,
        count,
    );
    assert!(
        cast_ok >= min_voter_successes,
        "cast_vote success rate {}/{} < 95%",
        cast_ok,
        count,
    );
    assert!(
        total_enqueued >= min_share_enqueue_successes,
        "share enqueue success rate {}/{} < 95%",
        total_enqueued,
        total_shares_expected,
    );
    assert!(
        final_share_count as usize >= min_share_submit_successes,
        "share processing success rate {}/{} < 95%",
        final_share_count,
        total_enqueued,
    );
    assert_eq!(
        final_tree_size, expected_after_cast,
        "unexpected final tree size on fresh chain"
    );
}
