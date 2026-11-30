# voting-config

`voting-config` signs and verifies `token-holder-voting-config` dynamic round entries.

`sign` emits `auth_version: 2` entries. The Ed25519 signature covers the domain-separated preimage `"zcash-shielded-vote:round-auth:v2" || round_id (32 raw bytes decoded from the 64-char lowercase-hex rounds key) || ea_pk (32 raw bytes decoded from base64) || pir_depth (u32 LE) || tier0_layers (u32 LE) || tier1_layers (u32 LE) || poly_len (u32 LE)`, binding each attestation to its round and the advertised `pir_layout` (including nested YPIR `poly_len`): a signed `ea_pk` cannot be replayed under a different round id, and `pir_layout` cannot be swapped under attested rounds. Pass the layout with `--pir-depth/--tier0-layers/--tier1-layers/--poly-len` (poly_len is 2048 or 4096); the full layout must match the target config (checked on `--merge`). Changing `pir_layout` therefore invalidates every round signature — re-sign all active rounds in the same change. `verify` still accepts legacy `auth_version: 1` entries (signature over only the raw `ea_pk`) in mixed files during migration, but new signatures are always v2 and wallets authenticate v2 only. Other wrapper fields such as vote servers and PIR endpoints are validated by CI, but are not signed by this scheme.

## Generate a key

```bash
voting-config keygen --signer-id valar-2026-q2 --out ./valar-2026-q2.seed
```

The private key file is `base64(seed)` for an Ed25519 keypair. Keep it out of git. The command also prints a JSON object ready to paste into `static-voting-config-sample.json` under `trusted_keys`.

If `--out` is omitted, the seed is printed to stdout for one-shot offline workflows.

## Sign a round entry

```bash
voting-config sign \
  --round-id 2771bf7f23f05ffee61d65b9fbd039b550033899e78a0b343f8928850cf7a305 \
  --ea-pk '<base64 32-byte ea_pk>' \
  --signer-id valar-2026-q2 \
  --privkey-file ./valar-2026-q2.seed \
  --pir-depth 19 \
  --tier0-layers 12 \
  --tier1-layers 7 \
  --poly-len 4096
```

The command prints a `rounds[round_id]` entry. To update a config file in place:

```bash
voting-config sign \
  --round-id 2771bf7f23f05ffee61d65b9fbd039b550033899e78a0b343f8928850cf7a305 \
  --ea-pk '<base64 32-byte ea_pk>' \
  --signer-id valar-2026-q2 \
  --privkey-file ./valar-2026-q2.seed \
  --pir-depth 19 \
  --tier0-layers 12 \
  --tier1-layers 7 \
  --poly-len 4096 \
  --merge ./dynamic-voting-config.json
```

Private-key input can come from exactly one of:

- `--privkey-file <path>`
- `--privkey-stdin`
- `VOTING_CONFIG_PRIVKEY`

## Attest a round's ballot

Pass `--round-file` to also bind the round's displayed ballot: round title, description and discussion link, plus each proposal's title, description, ZIP number, forum link and options, in order. Save the round from a node you trust, not from a vote server you do not operate:

```bash
curl -s https://<your-node>/shielded-vote/v1/round/<round_id> > round.json

voting-config sign \
  --round-id <round_id> \
  --ea-pk '<base64 32-byte ea_pk>' \
  --signer-id valar-2026-q2 \
  --privkey-file ./valar-2026-q2.seed \
  --pir-depth 19 --tier0-layers 12 --tier1-layers 7 --poly-len 4096 \
  --round-file round.json \
  --merge ./dynamic-voting-config.json
```

The command refuses a round file whose `vote_round_id` or `ea_pk` differs from the flags, prints the ballot (quoted, so stray whitespace is visible) and its `ballot_digest` on stderr, and adds to the entry:

```json
"ballot_attestation": {
  "ballot_digest": "<64 lowercase hex>",
  "signatures": [{ "key_id": "...", "alg": "ed25519", "sig": "<base64>" }]
}
```

The signature covers `"zcash-shielded-vote:round-auth:v3" || round_id || ea_pk || pir_layout (4 x u32 LE) || ballot_digest`. The digest is SHA-256 of the canonical ballot encoding defined in `zcash_voting`'s `docs/ballot_authentication.md`; `internal/votingconfig/testdata/ballot_digest_v1.json` holds the shared vectors. Read the printed ballot before publishing: the signature attests that this is the content wallets should display.

The field is additive. Wallets that predate it ignore it, and merges keep it: re-signing the v2 entry without `--round-file` leaves the existing attestation in place, and merging an attestation over a different digest is refused. `verify` fails on any attestation that does not verify. Wallets treat such an attestation as absent (or skip the round, under the requirement below), so the round loses its ballot binding.

### Keeping attestations valid

An attestation binds `pir_layout` and counts only while its signing key is in `trusted_keys`. Changing the dynamic config's layout, or removing a key that signed attestations, makes them stale. Before either change, re-attest each affected round with `--round-file` under the new layout or key. Re-attesting replaces your own key's signature and keeps the other signers'; the attestation verifies once any one signature does.

`sign --merge` cannot see the trust anchor, so it does not check an attestation it carries over and prints a warning when it does so. Pass `--static-config static-voting-config.json` to have it check the merged entry as `verify` would and refuse to write a stale one. The admin config-PR merge always checks, and rejects a v2 re-sign whose carried attestation is stale; re-attest with the CLI first.

### Correcting an attestation

Merges refuse to replace an attestation with one over a different digest, so a wrong attestation is never overwritten by accident. To correct one deliberately, delete the round's `ballot_attestation` object from the dynamic config by hand, re-sign with `--round-file` from a corrected round file, have every other signer re-attest, and run `verify` before publishing.

### Requiring attestations

The dynamic-config host can strip an attestation without breaking the v2 signatures. To make attestations mandatory, set `"require_ballot_attestation": true` in the hash-pinned static config. Wallets then skip any round without a valid attestation, and `verify` and the admin config-PR merge reject an entry that lacks one. `verify` checks every round in the dynamic config, and wallets apply the requirement to every round, so roll it out in this order:

1. Attest every round still listed in the dynamic config with `--round-file`, or remove rounds that no longer need to be listed. Rounds left unattested, including live or recently finished ones, disappear from wallets that pick up the flag.
2. Run `verify` against a static config with the flag set, and confirm it passes.
3. Publish the static config with the flag. Its hash is pinned in wallets, so the flag takes effect only through a wallet release.

From then on, every new round needs a CLI signer to attest it: the admin UI signs only the v2 payload, so its config PRs are rejected.

## Verify a config

```bash
voting-config verify \
  --config dynamic-voting-config.json \
  --static-config static-voting-config-sample.json
```

Use `--json` for CI output.

## Key rotation

Add the new public key to `static-voting-config-sample.json` under `trusted_keys`, sign new or updated round entries with the new `key_id`, and keep old trusted keys until every shipped wallet release has dropped them from its bundled trust anchor.
