# Suite 1: P-521 tally

Suite 1 rounds commit every vote share on Pallas, as before, but encrypt it
with ElGamal on P-521. A 144-byte bridge proof ties the two. The ceremony,
partial decryptions and tally run on P-521. Suite 0 (Pallas ElGamal) rounds
keep working unchanged.

A round's suite is fixed when its creation executes and stored as
`VoteRound.crypto_suite`. `0` or absent is suite 0.

## Cutover

The `v1.8.0` upgrade sets the suite 1 activation height to the upgrade
height. Every round whose creation executes at or after it must set
`MsgCreateVotingSession.crypto_suite = 1`. A suite 0 creation, including a
coordinator action proposed earlier and approved later, fails. Schedule the
upgrade in the gap between rounds:

1. Let every open round finish.
2. Upgrade. `ProtocolCapabilities` (`GET /shielded-vote/v1/protocol-capabilities`)
   now reports `suite1_activation_height`.
3. Each validator generates and registers a P-521 key (below).
4. Set `supported_versions.tally` to `"v1"` in the voting config only once
   the wallet release is in every store. That release accepts both tally
   versions (`"v0"` and `"v1"`), so it can ship well ahead of the flip.
5. Create the next round. The admin UI sets `crypto_suite` from
   `suite1_activation_height`; the CLI takes `crypto_suite` in its JSON.

## Validator keys

Suite 1 deals are sealed with HPKE to a long-lived P-521 key per validator.
A suite 1 round snapshots the bonded validators that registered one.

```bash
svoted p521-keygen --home ~/.svoted            # writes p521.sk and p521.pk
svoted tx vote register-p521-key --from <validator> --chain-id <chain>
svoted tx vote rotate-p521-key --from <validator> --chain-id <chain>   # later, outside a ceremony
```

The node reads the secret key from `vote.p521_sk_path` in `app.toml`. When
that is unset it uses `p521.sk` next to `vote.pallas_sk_path`. Keep the file
mode `0600`. The node loads the key once, as it does the Pallas key, so
restart it after `rotate-p521-key`. `GET /shielded-vote/v1/p521-keys` lists
registered keys.

## Ceremony

The Joint-Feldman DKG runs on P-521 on the existing state machine, with a
fresh threshold key every round.

- **Deals** are sealed with RFC 9180 HPKE in base mode, DHKEM(P-521,
  HKDF-SHA512), HKDF-SHA512 and ChaCha20-Poly1305, to the recipient's
  registered key. The HPKE info is `LP("ShieldedVote-dkg-deal-v1") ||
  LP(chain_id) || LP(round_id) || LP(dealer) || LP(recipient)`. A payload is
  a 133-byte encapsulated key and an 82-byte sealed share.
- **Dealer proof.** `ContributeDKG` checks each dealer's Schnorr proof
  `R || z` of its constant term: `[z]G' == R + [c]C_0` with
  `c = LE(BLAKE2b-512(LP("ShieldedVote-dkg-pok-v1") || LP(chain_id) ||
  LP(round_id) || LP(dealer) || G' || u32le(t) || LP(C_0) .. LP(C_t-1) || R))`.
- **Feldman checks.** Before acking, a validator checks each opened share
  against its dealer's commitments and the summed share against the round's
  combined commitments. It writes the share to disk before the ack, so a
  restart recovers it.
- **Scalars.** Secret scalars use constant-time `filippo.io/bigmod`
  arithmetic and points use `filippo.io/nistec`. `math/big` only touches the
  public group order. Lagrange denominators are public and are inverted in
  variable time.

## Tally

- **Partial decryptions.** Each validator posts `D_i = [s_i]A` for every
  accumulator with a Chaum-Pedersen proof `c || z` that
  `log_G'(VK_i) = log_A(D_i)`, where `VK_i` comes from the round's combined
  Feldman commitments and
  `c = LE(BLAKE2b-512(LP("ShieldedVote-pd-dleq-v1") || G' || VK_i || A || D_i || R1 || R2))`.
  An identity `A` takes an identity `D_i` and no proof.
- **Solving.** Once t partials are stored, one background job per round
  Lagrange-combines them across cores and solves `sum B - [s]A = [V]G'` with
  baby-step giant-step. The 2^18-entry baby-step table is built in the
  background at startup. `PrepareProposal` injects `MsgSubmitTally` once the
  job is done, and a restart just runs the job again.
- **Bound.** Totals must be below 2^28, which covers the full supply.
- **`SubmitTally`** recombines the stored partials and checks
  `sum B - [s]A == [V]G'` for every entry. A (proposal, decision) with no
  accumulator must have a zero total.

## Wire changes

- `MsgCastVote.ea_pk_digest` (field 13): 32 bytes for suite 1 casts, empty
  for suite 0. It is
  `BLAKE2b-256(LP("ShieldedVote-eapk-v1") || u32le(1) || ea_pk)` and is
  appended to all three cast sighashes (after `vote_comm_tree_anchor_height`
  for a single cast, after each action's `proposal_id` in a batch).
- `MsgRevealShare` for suite 1 carries `p521_ciphertext` (134 bytes),
  `share_commitment` (32) and `bridge_proof` (144) and no `enc_share`.
- The helper's `POST /shielded-vote/v1/shares` takes `p521_share`
  (`share_index`, `commitment`, `ciphertext`, `bridge_proof`) instead of
  `enc_share` for suite 1 rounds. It checks the share's commitment, the tree
  leaf and the bridge before acknowledging, and answers 400 on failure.
- Round authorization `auth_version: 3` signs suite 1 rounds:
  `"zcash-shielded-vote:round-auth:v3" || round_id || u32le(crypto_suite) ||
  u32le(len(ea_pk)) || ea_pk || pir_depth || tier0_layers || tier1_layers ||
  poly_len` (u32 LE each). `voting-config sign` picks v2 or v3 from the
  `ea_pk` length.

## Stored state

Tally accumulators hold `(sum A, sum B)` as 134 bytes. A half that sums to
the identity, which has no SEC 1 encoding, is stored as 67 zero bytes; a
partial decryption of an identity `A` is 67 zero bytes with no DLEQ proof.
Genesis export and import use the same encoding.

## Local devnet

```bash
SVOTE_SUITE1_ACTIVATION_HEIGHT=1 make init   # every round is suite 1
make start
```

`init.sh` and `init_multi.sh` seed the genesis validator's P-521 key. Other
validators register theirs with `register-p521-key` once bonded.
