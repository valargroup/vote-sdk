//! A complete Bonsai vote on a running chain: Alice, Bob and Carol delegate with the Bonsai
//! delegation proof, vote with Valar's vote proof, and post all 16 shares themselves with
//! Valar's share reveal proof. No helper server takes part. All keys are made up: the Bonsai
//! ones are in `testdata/bonsai_voters.txt`, and `bonsai-prover` makes their proofs.

use std::{
    sync::Arc,
    time::{Duration, Instant},
};

use base64::{engine::general_purpose::STANDARD as B64, Engine};
use e2e_tests::{
    api::{self, commitment_tree_latest, commitment_tree_next_index, get_json, post_json_once},
    bonsai::{now, open_round, published_totals},
    payloads::cast_vote_payload_real,
    tree_transport::ReqwestTreeTransport,
};
use ff::{Field, PrimeField};
use group::{Curve, GroupEncoding};
use orchard::keys::{FullViewingKey, Scope, SpendAuthorizingKey, SpendingKey};
use pasta_curves::{arithmetic::CurveAffine, pallas};
use rand::{rngs::OsRng, seq::SliceRandom};
use serde_json::{json, Value};
use vote_commitment_tree::TreeClient;
use vote_commitment_tree_client::http_sync_api::HttpTreeSyncApi;
use voting_circuits::{
    share_reveal::{build_share_reveal, create_share_reveal_proof},
    vote_proof::{
        build_vote_proof_from_delegation, derive_vote_authority_transition, VoteProofBundle,
    },
    MAX_PROPOSAL_AUTHORITY,
};

/// Valar's vote code takes ballots as notes of 0.125 ZEC.
const VALAR_BALLOT: u64 = 12_500_000;
/// One ballot of a Bonsai round.
const BONSAI_BALLOT: u64 = 1_000_000;
const ADDRESS_INDEX: u32 = 0;
const PROPOSAL: u32 = 1;
const YES: u32 = 0;
const NO: u32 = 1;
const SHARES: usize = 16;

fn b64(bytes: &[u8]) -> String {
    B64.encode(bytes)
}

fn step(start: Instant, message: &str) {
    println!("[{:>5.1}s] {message}", start.elapsed().as_secs_f64());
}

/// Runs `bonsai-prover` and returns the words it prints.
fn bonsai_prover(command: &[String], voters: &[Voter]) -> Vec<String> {
    let output = std::process::Command::new(std::env::var("BONSAI_PROVER").expect("BONSAI_PROVER"))
        .args(command)
        .args(voters.iter().map(|v| v.balance.to_string()))
        .output()
        .expect("run bonsai-prover");
    assert!(
        output.status.success(),
        "{}",
        String::from_utf8_lossy(&output.stderr)
    );
    let text = String::from_utf8(output.stdout).expect("text");
    text.split_whitespace().map(str::to_string).collect()
}

fn xy(point: pallas::Affine) -> (pallas::Base, pallas::Base) {
    let c = Option::<pasta_curves::arithmetic::Coordinates<_>>::from(point.coordinates())
        .expect("not the identity");
    (*c.x(), *c.y())
}

fn decode_point(bytes: &[u8; 32]) -> pallas::Affine {
    Option::from(pallas::Affine::from_bytes(bytes)).expect("a point")
}

#[derive(Clone)]
struct Voter {
    name: &'static str,
    decision: u32,
    balance: u64,
    number: usize,
    voting_key: SpendingKey,
    van_comm_rand: pallas::Base,
}

impl Voter {
    fn new(name: &'static str, number: usize, zatoshi: u64, decision: u32) -> Self {
        Self {
            name,
            decision,
            balance: zatoshi / BONSAI_BALLOT,
            number,
            voting_key: SpendingKey::random(&mut OsRng),
            van_comm_rand: pallas::Base::random(&mut OsRng),
        }
    }

    fn address_xs(&self) -> (pallas::Base, pallas::Base) {
        let fvk: FullViewingKey = (&self.voting_key).into();
        let address = fvk.address_at(ADDRESS_INDEX, Scope::External);
        let g_d = address.g_d().to_affine();
        let pk_d = address.pk_d().inner().to_affine();
        (xy(g_d).0, xy(pk_d).0)
    }

    fn delegate(&self, voters: &[Voter], round_id: pallas::Base) -> Value {
        let (g_d_x, pk_d_x) = self.address_xs();
        let mut command = vec!["prove".to_string(), self.number.to_string()];
        command.extend(
            [round_id, g_d_x, pk_d_x, self.van_comm_rand].map(|v| hex::encode(v.to_repr())),
        );
        let printed = bonsai_prover(&command, voters);
        let [nullifier, van, proof] = [0, 1, 2].map(|i| hex::decode(&printed[i]).expect("hex"));
        let expected = derive_vote_authority_transition(
            &self.voting_key,
            ADDRESS_INDEX,
            self.balance * VALAR_BALLOT,
            self.van_comm_rand,
            round_id,
            u64::from(PROPOSAL),
            MAX_PROPOSAL_AUTHORITY,
        )
        .expect("a transition");
        assert_eq!(van, expected.vote_authority_note_old.to_repr());
        json!({
            "vote_round_id": b64(&round_id.to_repr()),
            "bonsai_nullifier": b64(&nullifier),
            "van_cmx": b64(&van),
            "proof": b64(&proof),
        })
    }

    fn vote(
        &self,
        tree: &TreeClient,
        position: u64,
        anchor: u32,
        round_id: pallas::Base,
        ea_pk: pallas::Affine,
        decision: u32,
    ) -> (Value, VoteProofBundle) {
        let path = tree.witness(position, anchor).expect("the VAN's path");
        let alpha = pallas::Scalar::random(&mut OsRng);
        let bundle = build_vote_proof_from_delegation(
            &self.voting_key,
            ADDRESS_INDEX,
            self.balance * VALAR_BALLOT,
            self.van_comm_rand,
            round_id,
            path.auth_path().map(|hash| hash.inner()),
            position as u32,
            anchor,
            u64::from(PROPOSAL),
            u64::from(decision),
            ea_pk,
            alpha,
            MAX_PROPOSAL_AUTHORITY,
            false,
        )
        .expect("a vote proof");
        let instance = &bundle.instance;
        let mut signed = b"SVOTE_CAST_VOTE_SIGHASH_V0".to_vec();
        signed.extend(round_id.to_repr());
        signed.extend(bundle.r_vpk_bytes);
        signed.extend(instance.van_nullifier.to_repr());
        signed.extend(instance.vote_authority_note_new.to_repr());
        signed.extend(instance.vote_commitment.to_repr());
        signed.extend(pallas::Base::from(u64::from(PROPOSAL)).to_repr());
        signed.extend(pallas::Base::from(u64::from(anchor)).to_repr());
        let sighash = blake2b_simd::Params::new().hash_length(32).hash(&signed);
        let signature: [u8; 64] = (&SpendAuthorizingKey::from(&self.voting_key)
            .randomize(&alpha)
            .sign(&mut OsRng, sighash.as_bytes()))
            .into();
        let payload = cast_vote_payload_real(
            &round_id.to_repr(),
            anchor,
            &instance.van_nullifier.to_repr(),
            &instance.vote_authority_note_new.to_repr(),
            &instance.vote_commitment.to_repr(),
            PROPOSAL,
            &bundle.proof,
            &bundle.r_vpk_bytes,
            &signature,
        );
        (payload, bundle)
    }
}

struct Share {
    voter: usize,
    index: usize,
}

fn share_payload(
    bundle: &VoteProofBundle,
    decision: u32,
    index: usize,
    tree: &TreeClient,
    position: u64,
    anchor: u32,
    round_id: pallas::Base,
) -> Value {
    let share = &bundle.encrypted_shares[index];
    let (c1_x, c1_y) = xy(decode_point(&share.c1));
    let (c2_x, c2_y) = xy(decode_point(&share.c2));
    let path = tree.witness(position, anchor).expect("the vote's path");
    let reveal = build_share_reveal(
        path.auth_path().map(|hash| hash.inner()),
        position as u32,
        bundle.share_comms,
        bundle.share_blinds[index],
        c1_x,
        c2_x,
        c1_y,
        c2_y,
        index as u32,
        pallas::Base::from(u64::from(PROPOSAL)),
        pallas::Base::from(u64::from(decision)),
        round_id,
    );
    let proof = create_share_reveal_proof(reveal.circuit, &reveal.instance).expect("a proof");
    json!({
        "share_nullifier": b64(&reveal.instance.share_nullifier.to_repr()),
        "enc_share": b64(&[share.c1, share.c2].concat()),
        "proposal_id": PROPOSAL,
        "vote_decision": decision,
        "proof": b64(&proof),
        "vote_round_id": b64(&round_id.to_repr()),
        "vote_comm_tree_anchor_height": anchor,
    })
}

fn send(route: &str, body: &Value) -> String {
    let (status, reply) = post_json_once(&format!("/shielded-vote/v1/{route}"), body).expect(route);
    assert_eq!(
        (status, reply["code"].as_i64()),
        (200, Some(0)),
        "{route}: {reply}"
    );
    reply["tx_hash"]
        .as_str()
        .expect("a transaction hash")
        .to_string()
}

fn refused(route: &str, body: &Value, reason: &str) {
    let (status, reply) = post_json_once(&format!("/shielded-vote/v1/{route}"), body).expect(route);
    assert!(
        status != 200 || reply["code"].as_i64() != Some(0),
        "{route} was accepted: {reply}"
    );
    assert!(
        reply.to_string().contains(reason),
        "{route}: refused for another reason: {reply}"
    );
}

fn wait_committed(hash: &str) {
    for _ in 0..240 {
        let (status, reply) = get_json(&format!("/shielded-vote/v1/tx/{hash}")).expect("tx");
        if status == 200 {
            return;
        }
        assert_eq!(status, 404, "a block refused {hash}: {reply}");
        std::thread::sleep(Duration::from_millis(250));
    }
    panic!("{hash} never reached a block");
}

fn synced_tree(round: &str, positions: &[u64]) -> (TreeClient, u32) {
    let (height, root, _) = commitment_tree_latest(round).expect("a vote tree");
    let mut tree = TreeClient::empty();
    positions
        .iter()
        .for_each(|&position| tree.mark_position(position));
    let source = HttpTreeSyncApi::new(&api::base_url(), round, Arc::new(ReqwestTreeTransport));
    tree.sync(&source).expect("the tree syncs");
    let local = tree
        .root_at_height(height as u32)
        .expect("a root at the anchor");
    assert_eq!(
        b64(&local.to_repr()),
        root,
        "our tree and the chain's differ"
    );
    (tree, height as u32)
}

#[test]
#[ignore = "requires a running chain: use scripts/bonsai_practice_vote.sh"]
fn a_complete_bonsai_vote() {
    if std::env::var_os("BONSAI_PROVER").is_none() {
        println!("Skipped: run scripts/bonsai_practice_vote.sh for the Bonsai practice vote.");
        return;
    }
    let start = Instant::now();
    let seconds: u64 = std::env::var("BONSAI_ROUND_SECONDS").map_or(240, |s| s.parse().unwrap());
    let voters = [
        Voter::new("Alice", 0, 500_000_000, YES),
        Voter::new("Bob", 1, 849_300_000, NO),
        Voter::new("Carol", 2, 10_000_000_000, YES),
    ];
    assert_eq!(voters.each_ref().map(|v| v.balance), [500, 849, 10_000]);
    let printed = bonsai_prover(&["list".to_string()], &voters);
    let list_root = hex::decode(&printed[0]).unwrap().try_into().unwrap();
    let list_size = printed[1].parse().unwrap();
    step(start, "address list made");
    for voter in &voters {
        let ballots = |n: u64| n as f64 * BONSAI_BALLOT as f64 / 1e8;
        println!("{}: counts as {} ZEC", voter.name, ballots(voter.balance));
    }

    let vote_end = now() + seconds;
    let title = "Should ZEC held at Bonsai addresses count in future coinholder votes?";
    let round = open_round(&[title], list_root, list_size, vote_end);
    let round_id: pallas::Base = Option::from(pallas::Base::from_repr(
        hex::decode(&round).unwrap().try_into().unwrap(),
    ))
    .expect("a canonical round ID");
    let ea_pk = decode_point(&api::get_round_ea_pk(&round).unwrap().try_into().unwrap());
    step(start, &format!("round {round} is open"));

    let delegations: Vec<_> = voters
        .iter()
        .map(|v| v.delegate(&voters, round_id))
        .collect();
    step(start, "3 delegation proofs made");
    let hashes: Vec<_> = delegations
        .iter()
        .map(|body| {
            let hash = send("delegate-bonsai", body);
            wait_committed(&hash);
            hash
        })
        .collect();
    assert_eq!(hashes.len(), voters.len());
    assert_eq!(commitment_tree_next_index(&round), Some(3));
    let again = Voter {
        voting_key: SpendingKey::random(&mut OsRng),
        ..voters[0].clone()
    };
    refused(
        "delegate-bonsai",
        &again.delegate(&voters, round_id),
        "nullifier",
    );
    assert_eq!(commitment_tree_next_index(&round), Some(3));
    step(
        start,
        "3 delegations in blocks, Alice's second delegation (new key) refused",
    );

    let (tree, anchor) = synced_tree(&round, &[0, 1, 2]);
    let votes: Vec<_> = (0u64..)
        .zip(&voters)
        .map(|(at, v)| v.vote(&tree, at, anchor, round_id, ea_pk, v.decision))
        .collect();
    let second = voters[0].vote(&tree, 0, anchor, round_id, ea_pk, NO).0;
    step(start, "3 vote proofs made");
    for (body, _) in &votes {
        wait_committed(&send("cast-vote", body));
    }
    assert_eq!(commitment_tree_next_index(&round), Some(9));
    refused("cast-vote", &second, "nullifier");
    step(start, "3 votes in blocks, Alice's second vote refused");

    let position = |voter: usize| 4 + 2 * voter as u64;
    let (tree, anchor) = synced_tree(&round, &[position(0), position(1), position(2)]);
    let mut shares: Vec<_> = (0..voters.len())
        .flat_map(|voter| (0..SHARES).map(move |index| Share { voter, index }))
        .collect();
    shares.shuffle(&mut OsRng);
    let mut sent = Vec::new();
    for Share { voter, index } in &shares {
        let (bundle, decision) = (&votes[*voter].1, voters[*voter].decision);
        let at = position(*voter);
        let body = share_payload(bundle, decision, *index, &tree, at, anchor, round_id);
        sent.push(send("reveal-share", &body));
    }
    step(start, "48 shares proved and sent, mixed together");
    sent.iter().for_each(|hash| wait_committed(hash));
    let (bundle, decision) = (&votes[2].1, voters[2].decision);
    let repeat = share_payload(bundle, decision, 0, &tree, position(2), anchor, round_id);
    refused("reveal-share", &repeat, "nullifier");
    step(
        start,
        &format!(
            "48 shares in blocks, a repeat with a new proof refused, {} s to spare",
            vote_end as i64 - now() as i64
        ),
    );

    let totals = published_totals(&round, seconds + 120);
    let zec = |option: u32| {
        totals
            .get(&(u64::from(PROPOSAL), u64::from(option)))
            .copied()
            .unwrap_or(0) as f64
            * BONSAI_BALLOT as f64
            / 1e8
    };
    step(
        start,
        &format!(
            "Yes: {} ZEC, No: {} ZEC, Abstain: {} ZEC",
            zec(YES),
            zec(NO),
            zec(2)
        ),
    );
    assert_eq!((zec(YES), zec(NO), zec(2)), (105.0, 8.49, 0.0));
}
