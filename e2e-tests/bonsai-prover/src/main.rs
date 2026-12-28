//! Plays the Bonsai side of a made-up voter for the end-to-end tests. A separate program, because
//! `bonsai-vote` needs newer Zcash crates than the chain and the wallet in `e2e-tests`.
//!
//! `bonsai-prover list <balance>...` prints the address list's root and size.
//! `bonsai-prover prove <voter> <round> <g_d_x> <pk_d_x> <van_comm_rand> <balance>...` prints the
//! nullifier, the VAN and the proof. Field elements are 32 little-endian bytes in hex.
//! `bonsai-prover fixtures <folder>` writes the delegations that the Go tests read: the five
//! public inputs in order, then the proof.

use bonsai_vote::{
    commitment,
    delegation::{gov_null_hash, van_commitment_hash, AddressList, Fp},
    vote_nk,
};
use bonsai_vote_circuit::{Instance, Key, Witness};
use ff::PrimeField;

struct Voter {
    sk_seed: [u8; 20],
    public_key: [u8; 40],
    siblings: [[u8; 20]; 16],
}

/// Made-up keys, one per line: `SK.seed public_key siblings`.
fn voters() -> Vec<Voter> {
    let parse = |line: &str| {
        let mut parts = line.split(' ').map(|part| hex::decode(part).expect("hex"));
        let mut next = || parts.next().expect("three parts");
        let (sk_seed, public_key, siblings) = (next(), next(), next());
        Voter {
            sk_seed: sk_seed.try_into().expect("20 bytes"),
            public_key: public_key.try_into().expect("40 bytes"),
            siblings: core::array::from_fn(|i| siblings[20 * i..20 * (i + 1)].try_into().unwrap()),
        }
    };
    include_str!("../../testdata/bonsai_voters.txt")
        .lines()
        .map(parse)
        .collect()
}

/// The voters with these balances, among nine other addresses.
fn address_list(voters: &[Voter], balances: &[String]) -> AddressList {
    assert_eq!(voters.len(), balances.len(), "a balance per voter");
    let mut entries: Vec<_> = voters
        .iter()
        .zip(balances)
        .map(|(voter, n)| (commitment(voter.public_key), n.parse().expect("ballots")))
        .collect();
    entries.extend((1u8..=9).map(|i| ([i * 27; 32], 10 * u64::from(i))));
    AddressList::new(entries).expect("a valid list")
}

fn field(text: &str) -> Fp {
    let bytes = hex::decode(text)
        .expect("hex")
        .try_into()
        .expect("32 bytes");
    Option::from(Fp::from_repr(bytes)).expect("a canonical field element")
}

/// `ComputeBonsaiDelegationTag` in `x/vote/types/bonsai.go`.
fn message_tag(values: [Fp; 3]) -> Fp {
    let mut hash = blake2b_simd::Params::new().hash_length(32).to_state();
    hash.update(b"SVOTE_DELEGATE_BONSAI_V1");
    for value in values {
        hash.update(&value.to_repr());
    }
    let mut tag: [u8; 32] = hash.finalize().as_bytes().try_into().unwrap();
    tag[31] &= 0x3f;
    Fp::from_repr(tag).expect("254 bits fit the field")
}

/// The public inputs and the proof of a voter's delegation to the voting key `(g_d_x, pk_d_x)`.
fn delegate(
    voter: &Voter,
    list: &AddressList,
    round: Fp,
    [g_d_x, pk_d_x, van_comm_rand]: [Fp; 3],
) -> (Instance, Vec<u8>) {
    let position = list
        .position(&commitment(voter.public_key))
        .expect("listed");
    let path = list.path(position);
    let balance = list.entries()[position as usize].1;
    let nk = vote_nk(round.to_repr(), voter.public_key, voter.sk_seed);
    let gov_null = gov_null_hash(nk, round);
    let van_comm = van_commitment_hash(g_d_x, pk_d_x, Fp::from(balance), round, van_comm_rand);
    let instance = Instance {
        vote_round_id: round,
        list_root: list.root(),
        gov_null,
        van_comm,
        ctx: message_tag([round, gov_null, van_comm]),
    };
    let witness = Witness {
        sk_seed: voter.sk_seed,
        public_seed: voter.public_key[..20].try_into().unwrap(),
        siblings: voter.siblings,
        balance,
        list_position: path.position,
        list_siblings: path.siblings,
        g_d_x,
        pk_d_x,
        van_comm_rand,
    };
    let key = Key::cached().expect("a key");
    let proof = key.prove(&instance, &witness).expect("a proof");
    (instance, proof)
}

fn main() {
    let args: Vec<String> = std::env::args().skip(1).collect();
    let voters = voters();
    match args[0].as_str() {
        "list" => {
            let list = address_list(&voters, &args[1..]);
            println!(
                "{} {}",
                hex::encode(list.root().to_repr()),
                list.entries().len()
            );
        }
        "prove" => {
            let voter = &voters[args[1].parse::<usize>().expect("a voter's number")];
            let [round, g_d_x, pk_d_x, rand] = core::array::from_fn(|i| field(&args[2 + i]));
            let list = address_list(&voters, &args[6..]);
            let (instance, proof) = delegate(voter, &list, round, [g_d_x, pk_d_x, rand]);
            println!(
                "{} {} {}",
                hex::encode(instance.gov_null.to_repr()),
                hex::encode(instance.van_comm.to_repr()),
                hex::encode(proof)
            );
        }
        "fixtures" => {
            let list = address_list(&voters, &["40", "67", "5"].map(String::from));
            for (name, voter, rand) in [
                ("bonsai_alice", 0, 103),
                ("bonsai_alice_again", 0, 104),
                ("bonsai_bob", 1, 105),
            ] {
                let van_opening = [101, 102, rand].map(Fp::from);
                let (instance, proof) = delegate(&voters[voter], &list, Fp::from(100), van_opening);
                let inputs = instance.to_halo2_instance();
                let mut bytes: Vec<u8> = inputs.iter().flat_map(|input| input.to_repr()).collect();
                bytes.extend(proof);
                let file = std::path::Path::new(&args[1]).join(format!("{name}.bin"));
                std::fs::write(file, bytes).expect("write the fixture");
            }
        }
        other => panic!("unknown command {other}"),
    }
}
