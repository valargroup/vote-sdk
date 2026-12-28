//! Opening a round with a Bonsai address list, and reading its totals.

use std::{
    collections::BTreeMap,
    time::{SystemTime, UNIX_EPOCH},
};

use base64::{engine::general_purpose::STANDARD as B64, Engine as _};
use serde_json::{json, Value};

use crate::{
    api::{
        self, broadcast_cosmos_msg, get_json, wait_for_create_round_id, wait_for_round_status,
        CosmosTxConfig, FIRST_VOTE_MANAGER_KEY_NAME, SESSION_STATUS_ACTIVE,
        SESSION_STATUS_FINALIZED,
    },
    payloads::coordinator_action_proposal_payload,
};

/// Seconds since 1970.
pub fn now() -> u64 {
    let since = SystemTime::now().duration_since(UNIX_EPOCH);
    since.expect("a clock after 1970").as_secs()
}

/// Opens a round with one Yes/No/Abstain question per title, ending at
/// `vote_end`, and waits until it takes votes. Returns the round ID in hex.
pub fn open_round(titles: &[&str], list_root: [u8; 32], list_size: usize, vote_end: u64) -> String {
    let config = CosmosTxConfig {
        key_name: FIRST_VOTE_MANAGER_KEY_NAME.to_string(),
        ..api::default_cosmos_tx_config()
    };
    let creator = api::key_account_address(&config.key_name, &config.home_dir).expect("a manager");
    let proposals: Vec<_> = (1..)
        .zip(titles)
        .map(|(id, title)| {
            json!({
                "id": id,
                "title": title,
                "description": "A practice vote with made-up addresses",
                "options": [
                    { "index": 0, "label": "Yes" },
                    { "index": 1, "label": "No" },
                    { "index": 2, "label": "Abstain" },
                ],
            })
        })
        .collect();
    let session = json!({
        "creator": creator,
        "snapshot_height": now(),
        "snapshot_blockhash": B64.encode([0xaa; 32]),
        "proposals_hash": B64.encode([0xbb; 32]),
        "vote_end_time": vote_end,
        "nullifier_imt_root": B64.encode([[1].as_slice(), &[0; 31]].concat()),
        "nc_root": B64.encode([[2].as_slice(), &[0; 31]].concat()),
        "proposals": proposals,
        "address_list_root": B64.encode(list_root),
        "address_list_size": list_size,
    });
    let message =
        coordinator_action_proposal_payload(&creator, session, "/svote.v1.MsgCreateVotingSession");
    let (_, reply) = broadcast_cosmos_msg(&message, &config).expect("create the round");
    assert_eq!(
        reply["code"].as_i64(),
        Some(0),
        "the round was refused: {reply}"
    );
    let round = wait_for_create_round_id(&reply).expect("a round ID");
    wait_for_round_status(&round, SESSION_STATUS_ACTIVE, 120_000, 500).expect("an active round");
    let state = api::get_round(&round).expect("the round");
    println!(
        "validators sharing the key: {}, needed to open totals: {}",
        state["ceremony_validators"].as_array().map_or(0, Vec::len),
        state["threshold"]
    );
    round
}

/// Waits for the published result: ballots by question and option.
pub fn published_totals(round: &str, wait_seconds: u64) -> BTreeMap<(u64, u64), u64> {
    wait_for_round_status(round, SESSION_STATUS_FINALIZED, wait_seconds * 1000, 1_000)
        .expect("a published result");
    let (status, reply) =
        get_json(&format!("/shielded-vote/v1/tally-results/{round}")).expect("the result");
    assert_eq!(status, 200);
    println!("published: {}", reply["results"]);
    let number = |value: &Value| value.as_u64().unwrap_or(0);
    let results = reply["results"].as_array().expect("results");
    results
        .iter()
        .map(|r| {
            let option = (number(&r["proposal_id"]), number(&r["vote_decision"]));
            (option, number(&r["total_value"]))
        })
        .filter(|&(_, ballots)| ballots > 0)
        .collect()
}
