//! A voter driven through the zcash_voting wallet library's public API.

use crate::api::post_helper_json;
use crate::payloads::{DelegationBundlePayload, SetupRoundFields};
use crate::setup::VoteProofDelegationData;
use ff::PrimeField;
use serde_json::Value;
use vote_commitment_tree::TreeClient;
use zcash_voting::round::{RoundParams, VotingDb};
use zcash_voting::types::{ShareCiphertext, SharePayload};
use zcash_voting::vote::{recovery_bundle, VanWitness, VoteSigner};
use zcash_voting::wire::VoteShareWireV2;
use zcash_voting::{Network, VotingHotkey};

const WALLET_ID: &str = "e2e";

/// One voter: a hotkey, the ballots it delegates, and its wallet database.
pub struct Voter {
    pub name: String,
    pub hotkey: VotingHotkey,
    pub ballots: u64,
    pub db: VotingDb,
    pub van_position: u64,
}

impl Voter {
    /// Creates a voter whose hotkey comes from `seed`, with an empty wallet
    /// database.
    pub fn new(name: impl Into<String>, seed: u8, ballots: u64) -> Self {
        Self {
            name: name.into(),
            hotkey: VotingHotkey::from_stored_secret(&[seed; 64], Network::Testnet)
                .expect("voting hotkey"),
            ballots,
            db: VotingDb::open_in_memory().expect("open VotingDb"),
            van_position: 0,
        }
    }

    /// Records the round, the delegation bundle and its confirmed VAN position
    /// the way the wallet's delegation lifecycle leaves them.
    pub fn store_delegation(
        &mut self,
        round_id_hex: &str,
        ea_pk: &[u8],
        fields: &SetupRoundFields,
        delegation: &DelegationBundlePayload,
        data: &VoteProofDelegationData,
        van_position: u64,
    ) {
        self.van_position = van_position;
        self.db.set_wallet_id(WALLET_ID);
        self.db
            .create_round(
                Network::Testnet,
                &RoundParams {
                    vote_round_id: round_id_hex.to_string(),
                    snapshot_height: fields.snapshot_height,
                    ea_pk: ea_pk.to_vec(),
                    nc_root: fields.nc_root.to_vec(),
                    nullifier_imt_root: fields.nullifier_imt_root.to_vec(),
                },
                None,
            )
            .expect("create_round");
        let tx1_sighash = shielded_vote_circuits::tx1::sighash(&delegation.tx1_effects)
            .expect("delegation TX1 effects should be canonical");
        let conn = self.db.conn();
        zcash_voting::storage::queries::insert_bundle(&conn, round_id_hex, WALLET_ID, 0, &[])
            .expect("insert_bundle");
        // Only the ZKP2 inputs matter here; the other delegation fields are
        // needed to rebuild a delegation proof, which these tests never do.
        zcash_voting::storage::queries::store_delegation_data(
            &conn,
            round_id_hex,
            WALLET_ID,
            0,
            data.van_comm_rand.to_repr().as_ref(),
            &[],
            &[0u8; 32],
            &[],
            &[0u8; 32],
            &delegation.cmx_new,
            &[0u8; 32],
            &[0u8; 32],
            &[0u8; 32],
            &delegation.van_cmx,
            data.total_note_value,
            self.hotkey.address_index(),
            &[],
            &tx1_sighash,
            &delegation.tx1_effects,
        )
        .expect("store_delegation_data");
        // The chain lifecycle records the confirmed VAN position; it has no
        // public writer, so set the column it fills.
        conn.execute(
            "UPDATE bundles SET van_leaf_position = ?1 WHERE round_id = ?2 AND wallet_id = ?3 AND bundle_index = 0",
            rusqlite::params![van_position as i64, round_id_hex, WALLET_ID],
        )
        .expect("record VAN position");
    }

    /// Signs with this voter's hotkey.
    pub fn signer(&self) -> VoteSigner<'_> {
        VoteSigner::hotkey(&self.hotkey)
    }

    /// Builds the helper wire v2 request for every share of a confirmed suite
    /// 1 vote, rebuilt from the vote's recovery bundle as the wallet does.
    /// `submit_at` is the reveal time (0 for now).
    pub fn share_requests(
        &self,
        round_id_hex: &str,
        proposal_id: u32,
        vc_position: u64,
        submit_at: u64,
    ) -> Vec<Value> {
        let recovery = recovery_bundle(&self.db, round_id_hex, 0, proposal_id)
            .expect("load recovery bundle")
            .expect("committed vote has a recovery bundle");
        let suite1 = recovery
            .suite1
            .as_ref()
            .expect("a suite 1 vote carries suite 1 shares");
        suite1
            .shares
            .iter()
            .map(|share| {
                let payload = SharePayload {
                    vote_round_id: recovery.vote_round_id.clone(),
                    shares_hash: recovery.shares_hash.to_vec(),
                    proposal_id,
                    vote_decision: recovery.vote_decision,
                    enc_share: ShareCiphertext::P521(share.clone()),
                    tree_position: vc_position,
                    all_enc_shares: Vec::new(),
                    share_comms: recovery.share_comms.iter().map(|c| c.to_vec()).collect(),
                    primary_blind: recovery.share_blinds[share.share_index as usize].to_vec(),
                };
                let wire = VoteShareWireV2::from_payload(&payload, Some(vc_position), submit_at)
                    .expect("helper wire v2 request")
                    .to_json()
                    .expect("serialize helper wire v2 request");
                serde_json::from_str(&wire).expect("wire v2 JSON")
            })
            .collect()
    }

    /// Sends every share of a confirmed suite 1 vote to the helper (see
    /// [`Self::share_requests`]) and returns how many were sent.
    pub fn send_shares(
        &self,
        round_id_hex: &str,
        proposal_id: u32,
        vc_position: u64,
        submit_at: u64,
    ) -> usize {
        let requests = self.share_requests(round_id_hex, proposal_id, vc_position, submit_at);
        for body in &requests {
            let (status, json) = post_helper_json("/shielded-vote/v1/shares", body)
                .unwrap_or_else(|e| panic!("POST {} share: {e}", self.name));
            assert!(
                status == 200 || status == 202,
                "helper rejected {} proposal {proposal_id} share {}: HTTP {status} {json:?}",
                self.name,
                body["p521_share"]["share_index"]
            );
        }
        requests.len()
    }
}

/// Returns the wallet's VAN witness at `position` from a synced tree, rooted
/// at `anchor_height`.
pub fn van_witness(tree: &TreeClient, position: u64, anchor_height: u32) -> VanWitness {
    let witness = tree.witness(position, anchor_height).expect("VAN witness");
    let path: Vec<Vec<u8>> = witness
        .auth_path()
        .iter()
        .map(|hash| hash.to_bytes().to_vec())
        .collect();
    VanWitness::from_wire(&path, position as u32, anchor_height).expect("VAN witness")
}
