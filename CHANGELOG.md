# Changelog

All notable changes to this repository will be documented in this file.

Historical changes before commit `704b202e2088b91caeaf2290cef85e4a9a759542` are untracked.

Instructions on coordinated upgrades can be found [here](https://setup.valargroup.org/#coordinated-upgrade).

## Unreleased

- Add proxy delegation's config tooling and delegate registration.
  `voting-config wallet-list` creates, signs and verifies a wallet's signed
  list of vetted delegates, each row naming the delegate's index, X handle and
  account address, and `voting-config verify` checks the dynamic config's
  proxy delegation extension, keeping every extension byte for byte. On the
  admin UI's Delegate page any Keplr account asks to be registered for its X
  handle through the admin server's new pending delegate queue
  (`POST /api/register-delegate`), then ballots on proxy rounds and retires.
  Coordinators check each post on the Delegate queue page and propose the
  registration. The admin UI also gains a Sign Wallet List page that shows
  every signed field before signing, decodes the proxy coordinator payloads
  for approvers, and offers a proxy delegation round when the chain reports
  the capability. See [cmd/voting-config/README.md](cmd/voting-config/README.md).

- Add proxy delegation itself: 0x09 batches that move a VAN's weight into
  delegation commitments with ZKP4 proofs, proposal-0 reveals that fill each
  delegate's pool, delegate ballots signed by the delegate's account
  (`MsgSubmitDelegateBallot`, `svoted tx vote submit-delegate-ballot`), and
  routing of the pools onto the delegates' ballots when a proxy round starts
  tallying. Coordinators create a proxy round with `create-voting-session
  --proxy-delegation`, which needs two approvals. Capability fields 4 and 5
  report the proxy delegation version and the circuit fingerprints, and the
  helper accepts pool shares. See [docs/proxy-delegation/contracts-v1.md](docs/proxy-delegation/contracts-v1.md).

- Add the proxy delegation wire types and delegate registry. The contract is
  [docs/proxy-delegation/contracts-v1.md](docs/proxy-delegation/contracts-v1.md).
  A delegate is a vote chain account: two coordinators register it with its X
  handle through the new `MsgRegisterDelegate` action
  (`svoted tx vote propose-register-delegate`), and only coordinators retire
  it, with `MsgSetDelegateStatus` (`set-delegate-status retire`). The
  registry is served by index and `sv1` address. Clients may now send
  `X-Svote-Codespace: 1` on `/tx/{hash}` to get `codespace` in the answer;
  without the header the body is unchanged. Validators activate proxy
  delegation with the `v1.8.0` upgrade at a halt between rounds.

- Send less to Sentry. Helper and chain REST events are named by their route
  template, such as `/shielded-vote/v1/share-status/{roundId}/{nullifier}`,
  never the raw path, and every event drops request bodies, query strings and
  cookies. Tags, extras, spans and breadcrumbs lose the keys that could link a
  share's reveal to its leaf (`proposal_id`, `tree_position`, `submit_at`,
  `vote_decision`, `delegate_index`, `d`), and the numbers after those names
  are redacted in error text. Each traced helper share now gets its own Sentry
  hub, so a failure event carries its own share's trace. See
  [docs/observability.md](docs/observability.md).

- Build the validator circuits on the voting-circuits 0.15 line (Zakura
  Common 5.4, `voting-crypto-deps` 0.5.0), pinned by git rev until the
  voting-circuits release with ZKP4 is out. The ZKP1 to ZKP3 verifying keys
  are byte-identical, so proofs from existing clients still verify. The Rust
  e2e tests move to the matching `zcash_voting` 5.4.1.

- Use 4 hour buckets instead of 3 hour buckets in public helper queue
  summaries for rounds of 7 to 21 days. Other round lengths keep their bucket
  sizes.

- Tell outdated apps apart from invalid delegation proofs. Clients may send the
  fingerprint of their delegation circuit key in an optional
  `X-Vote-Delegation-Key-V1` header on the two delegation routes; when it
  differs from the node's key, the vote API answers HTTP 422 with code 50 and
  an "update the app" message before broadcasting. Clients that omit the header
  are unaffected. Rejected delegations are logged and reported to Sentry with a
  `client_delegation_key` label. The check is API-only and does not change
  which transactions validators accept. See
  [docs/delegation-key-fingerprint.md](docs/delegation-key-fingerprint.md).
  Failure reporting also recognizes the chain's wrapped verifier errors without
  changing their existing transaction response codes.

- Update the Docker Rust builder to 1.97 so it supports the locked cryptography dependencies.

- Disable MPTCP persistently during Linux validator setup before package
  installation or service startup, and stop if the setting cannot be applied.
  Document the Linux MPTCP mitigation for CVE-2026-98432, including validator
  and proxy restarts and socket verification.

- Require Caddy 2.11.7 or newer for validator HTTPS setup and document how to
  update existing proxies without resetting validator state.
- Group unbonding and unbonded validators in an expandable section on the validators page, with jailed validators sorted last in each group.
- Correct the join runbook's production and staging admin URLs for validator funding requests.

## v1.7.0

- Publish the stable release for the coordinated `v1.7.0` upgrade. Runtime
  behavior and dependencies are unchanged from `v1.7.0-rc.1`.

## v1.7.0-rc.1

- Require a round- and dealer-bound Schnorr proof of knowledge for each DKG
  contribution's constant Feldman commitment. This prevents a last dealer
  from cancelling prior commitments to choose a known election secret.
  `MsgContributeDKG` gains `constant_term_proof`; validators must upgrade
  together through the `v1.7.0` plan before another ceremony because old
  contribution messages are rejected by the new consensus rule. The handler
  preserves existing rounds and stores. Candidate releases use `v1.7.0-rc.N`
  tags with the same plan name.

- Add a read-only round identity query and require an IMT verification
  acknowledgment in dashboard attestation and endorsement flows. Config PRs
  record the signed acknowledgment and preserve earlier signatures and records.
  The instructions link to `main` and provide public endpoint defaults. They
  repeat PIR's normal sync and tree construction, with raw-block verification
  available as an optional mode. No verification report upload is required.
  Older config-PR clients must refresh.

- Move every upgraded validator helper to the benchmarked default of two
  concurrent proof workers by introducing `max_concurrent_proofs_v3` and
  ignoring the legacy unversioned and v2 settings. Fresh validator, local, and
  benchmark configurations now emit the v3 key.
- Reduce the default REST request upload timeout from 30 seconds to 15 seconds,
  while preserving operator overrides in existing `app.toml` files.
- Keep Sentry error capture at 100% while disabling performance spans in
  staging and sampling high-volume helper processing and polling traces at 10%
  in production. Retain full production tracing for write routes and use
  Prometheus for exact operational totals. Limit request headers to basic HTTP
  metadata and omit client address fields from error and transaction events.
- Limit helper reveal retries to 48 hours after the first attempt, with at most
  five persisted proof attempts, counting attempts recorded before upgrade.
  Target older shares' final retry around the start of the last-minute window
  when it is sooner, while late shares can
  retry through its remainder. Keep checking commitment after the last attempt
  instead of treating mempool acceptance as failure. Reconcile committed shares
  before inactive-round rejection and cleanup to avoid false failure reports,
  while rejecting invalid local inputs before proving and reporting them at
  closure. Back off polling after the deadline even for rows without retry state.
- Expose Prometheus APM for helper share ingress and background processing on
  `/metrics`, with bounded outcome and stage labels that identify slow
  validation, tree, proof-generation, enqueue, and chain-broadcast work.
- Expose Prometheus latency, stage, outcome, in-flight, and batch-size metrics
  for vote transaction verification, including delegation, cast batches, and
  atomic delegation-and-cast signature and proof stages.
- Schedule helper shares fairly across voting rounds, isolate malformed rows,
  keep SQLite failures from spending share attempts or spinning the processor,
  give unresolved worker attempts a positive retry delay, prevent force-ready
  imports from duplicating active worker attempts, allow validated wallet retries
  to repair corrupt queued rows, and avoid exposing same-second request arrival
  order through FIFO dispatch.
- Reject casts for nonexistent round proposals before signature and proof
  verification, including atomic batches and mempool rechecks, preventing
  repeated verification of votes that cannot execute. Requires a coordinated
  validator upgrade because transaction validation and gas accounting change.
- Retain helper shares until a fresh node confirms committed round closure,
  preventing clock skew or stalled-chain cleanup from deleting active-round
  queues or emitting premature round-closed alerts.
- Speed up block processing by scanning and decoding voting rounds once per
  block while preserving round transitions and persisted state.
- Speed up archive catch-up and empty-block processing by reusing unchanged
  voting commitment tree roots in memory, without changing persisted state.

## v1.6.0-rc.0

- Prepare `v1.6.0-rc.0` as the first candidate for the `v1.6.0` coordinated
  binary cutover, activating atomic delegation-and-cast transactions that bind
  dependent cast proofs to the delegation-created VAN and ordered batch while
  committing only the final successor VAN and vote commitments.

## v1.5.0-rc.0

- Support up to 50 proposals per voting round, with the atomic vote-batch limit
  matching the round proposal limit and 16 encrypted shares per commitment.
- Prepare `v1.5.0-rc.0` as the first candidate for the `v1.5.0` coordinated
  binary cutover, activating atomic cast-vote batches with one batch-wide
  authorization digest,
  chained unchanged ZKP #2 proofs, deterministic wire encoding, and recovery
  events that retain every vote commitment while appending only the final VAN.
- Preserve CometBFT transaction event attributes exactly in transaction status
  responses instead of interpreting Base64-like plain text as encoded data.
- Close idle helper REST and local CometBFT RPC connections before their server
  timeouts, and reconcile interrupted broadcasts before retrying, so scheduled
  reveal submissions do not race stale pooled connections.
- Stop reporting reveal-share proofs as invalid when CheckTx sees a commitment
  anchor ahead of locally committed state, while keeping the transaction
  rejected and retaining alerts for block execution and proof verifier failures.
- Let coordinators review pending action payloads as decoded, copyable JSON in
  the approvals UI.

## v1.4.1

- Pause helper ingress and queued share processing until the local Comet node
  is caught up and its latest block is fresh.
- Default validator circuits to Zakura's optimized cryptography backend while
  preserving an explicit upstream Zcash mode for compatibility testing.
- Group share failures emitted by the configured helper instance by round,
  processing stage, and queue action, with separate round-close summaries.

## v1.4.0

- Let Shielded Vote Creator import its JSON exports as new editable drafts,
  with schema validation and fresh local IDs.
- Show production share queues only when a current vote-manager wallet is
  connected, while keeping the staging monitor visible to everyone.
- Keep at most 256 unique vote share submissions in each block, and reject
  proposals that bypass round-scoped deduplication or the submission cap.
- Honor Comet's final proposal byte budget after injected transactions, and
  reduce the consensus maximum block size to 5 MiB for fresh chains and the
  `v1.4.0` upgrade.
- Serialize first-round helper queue metadata writes so concurrent submissions
  are not rejected by SQLite writer contention. Use a new helper
  proof-concurrency key that defaults validator-hosted helpers to one worker and
  ignores the earlier value, so the coordinated upgrade does not require manual
  edits on every validator.
- Route default production and staging voting-config reads through the
  GitHub-primary `voting.valargroup.dev` gateway with its Cloudflare fallback.
- Make new Linux Cosmovisor validator services skip local pre-upgrade chain data
  copies while retaining the existing external identity backup requirement.
- Reject malformed, round-invalid, and internally inconsistent helper shares
  before queueing, while keeping validator and infrastructure failures alertable.
- Limit helper share queue selection to active rounds, and use a lightweight
  current-round query for Vote Status, Share Queues, and Attest Round. Keep
  completed history collapsed and load it only when requested.
- Exponentially back off repeated helper share checks at an unchanged committed
  height to two minutes while retaining urgent retries near vote close.

## v1.3.1

- Add a `v1.3.1` coordinated upgrade handler so testnet can rehearse the patch
  release and mainnet can skip the unapplied `v1.3.0` plan.
- Add a checksum-pinned validator maintenance script that persists
  `UNSAFE_SKIP_BACKUP=true`, verifies the restarted Cosmovisor service, and
  removes only validated `data-backup-Y-M-D` directories.
- After validator restarts, wait for CheckTx to receive a block time before
  generating another reveal proof, and prevent an unset time from being
  interpreted as an expired round. Limit each share to one outbound submission
  per locally committed height so a stalled chain cannot exhaust its retry
  budget. Add a dry-run-first validator recovery script that requeues every
  retained failed share in an active round for reconciliation.
- Generate voter-throughput delegation proofs for the round ID emitted by the
  live chain and remove the incompatible shared proof fixtures.

## v1.3.0

- Publish the standalone Linux AMD64 `voting-config` verifier and checksum with
  each release so config repositories can pin an immutable auth-v2-capable tool.
- Add `v1.3.0-rc.1` and `v1.3.0` coordinated upgrade handlers and align the
  verifier and end-to-end test stack on the new voting-crate release candidates.
- Bind dynamic round attestations to the round ID, election-authority key, and
  `pir_layout` (including nested YPIR `poly_len`) with domain-separated
  `auth_version: 2` signatures, preventing cross-round and parameter replay.
  The admin UI lists only active rounds for attestation and intentionally fixes
  the current `19/12/7` layout and `poly_len` 4096 at the authorization point
  to avoid an additional network dependency. This matches the wallet-side
  verification in
  [zcash_voting#172](https://github.com/valargroup/zcash_voting/pull/172).
- Upgrade CometBFT to v0.38.21 for its patched consensus implementation.
- Derive safe validator snapshot resets from the local genesis chain ID and
  reject conflicting overrides before stopping the service.
- Raise the maximum accepted Halo2 proof size and matching proof-generation
  buffer from 8 KiB to 15 KiB for the new 11,328-byte delegation and
  11,040-byte vote proofs.
- Exclude shares first received at or after a round's close time from close-time
  unsubmitted-share alerts.
- Preserve reveal-share witnesses after CheckTx acceptance while bounded retries
  check for the committed nullifier.

## v1.2.0

- Keep reveal-share witness data queued when CometBFT broadcast and transaction
  status retries cannot determine whether the transaction was accepted.
- Let the admin UI and snapshot-data API accept both legacy three-tier and
  runtime two-tier PIR snapshots, and compare PIR fleet roots using semantic
  root names. Preserve and validate the negotiated PIR layout when automated
  config PRs add signed rounds.
- Accept compact, versioned Ironwood transaction effects in delegation messages
  and derive the RedPallas signing digest directly instead of receiving it as a
  separate message field.
- Add `v1.2.0-rc.1` and `v1.2.0` coordinated upgrade handlers. Testnet can
  rehearse the release candidate after its historical `ironwood-v1` upgrade,
  while testnet and mainnet use `v1.2.0` for the final cutover. Mainnet can
  skip the unapplied `v1.1.0` plan and pick up its Ironwood changes in the same
  upgrade.
- Publish checksum-pinned Cosmovisor archives for both Linux architectures,
  require the upgrade scheduler to load them, and show the exact upgrade info
  before signing. New and migrated validators enable checksum-required
  auto-downloads, recover only chain-confirmed stale upgrade markers, and
  refuse migrations that leave an unmanaged or duplicate signer process.

## v1.1.0

- Use Ironwood commitment and nullifier roots with the Ironwood voting proof
  verifier. Staging uses Zcash Testnet, production uses Mainnet, and release
  candidates no longer replace stable release pointers. The production
  coordinated upgrade plan matches the `v1.1.0` release tag; the already-applied
  staging `ironwood-v1` plan remains supported. Stable releases become Latest
  only after their mutable release pointers are verified.

## v1.0.3

- Observability improvements and operational script fixes. No changes to the node.

## v1.0.2

### Changed

- Helper endpoints now return `503` when the local node has not produced a block for more than 3 minutes (based on local Comet `/status` `latest_block_time`), preventing share ingestion on stale nodes.

## v1.0.1

Operational migration script updates. Does not touch chain code.

- Ensure managed systemd services load `/etc/default/svoted` after Cosmovisor migration so deploy-time environment variables remain available.

## v1.0.0

This is the coordinated upgrade intended to be applied on mainnet.
Previously, we had state-breaks across minor versions that we would
apply to stage nodes directly. However, production is still running v0.9.x
up until v1.0.0.

### Added

- Add a `v1` x/upgrade handler in `app.RegisterUpgradeHandlers` so coordinated upgrades can use the same plan name across `svote-1`, `zvote-1`, and test chains.

## v0.11.0 - 2026-06-03

### Added

- Validator coordinated upgrade tooling: `update_chain.sh`, `_chain_upgrade_common.sh`, and `prepare-upgrade-artifacts.sh` for Cosmovisor pre-staging with stage-first safety guardrails.
- `join.sh` defaults to `--upgrade-mode cosmovisor` on Linux (`direct` on macOS); use `--upgrade-mode direct` to run svoted without Cosmovisor.
- Gated upgrade validation checklist and verification scripts for release and isolated-network testing.
- Let coordinator policy updates set `min_ceremony_validators` through
  `MsgUpdateVoteManagers`, expose the current value on the vote-managers query,
  and add propose/current-policy controls on the admin Approvals page.

### Changed

- Harden validator upgrade scripts: Cosmovisor from official GitHub releases with checksum verification, systemd path autodetection when run as root, cosmovisor tree ownership fixup, fail-closed wrapper in cosmovisor mode, defensive upgrade-plan JSON parsing, and split staging vs service checks in `verify-prestage`.

## v0.10.0 - 2026-06-03

### Changed

- Update Orchard to v0.14
- Raise TSS threshold to two thirds
- Reject Halo2 proofs with trailing unread transcript bytes at the Rust FFI
  verifier boundary, and update the Rust voting dependencies to the published
  `voting-circuits` 0.7.0 / `zcash_voting` 0.10.2 releases.
- Preserve DKG coefficient files through speculative ceremony ack proposals so
  validators can retry `MsgAckExecutiveAuthorityKey` if CometBFT advances to a
  later round before their proposal commits. Coefficients are now cleaned up only
  after committed state moves the round past the ceremony ack window.
- Keep helper reveal shares pending when local submit, round status, tree readiness, or Merkle path failures look like system readiness or transport problems instead of spending failed-share attempts.

## v0.9.7 - 2026-05-28

### Changed

- Enable the explorer uptime view in the deployed and local Ping.pub explorer configuration.
- Hide the governance view from the deployed and local Ping.pub explorer configuration.
- Retain failed share witness data until the normal purge path removes expired rounds, preserving rescue and export data after permanent failures.
