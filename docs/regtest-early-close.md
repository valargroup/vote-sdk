# Rehearse an early close on Regtest

Use a disposable single-validator network with chain ID `early-close-regtest-1`,
a dedicated node home and helper database, and exactly one active round. This
is a one-round experiment. Start with a fresh home for each run. The validator
records the first active round it sees on the upgraded binary. The helper
waits for that record before starting work.

## Prepare the queue

Build the original node from v1.8.0 and the upgraded node from this branch
with `make build-ffi` in separate checkouts. Start the original validator
with its helper enabled. Set `SVOTE_CHAIN_ID=early-close-regtest-1` for the
fixture and both nodes. Point `SVOTE_HOME`, `SVOTE_API_URL`, `SVOTE_NODE_URL`
and `HELPER_SERVER_URL` at this local network. Check that the helper uses
the same CometBFT RPC address. Use only test keys and test notes.

Run the fixture from this branch against the original node with the local
vote manager available.

```sh
SVOTE_USE_EXISTING_VOTE_MANAGER=1 STRESS_VOTER_COUNT=17 \
VOTER_CONCURRENCY=4 WAVE_SIZE=17 \
cargo test --release --locked --manifest-path e2e-tests/Cargo.toml \
  --test voter_throughput voter_throughput_stress -- --ignored --nocapture
```

Check that 16 shares are committed and 256 remain pending. Record the round ID
and public deadline. For wallet checks, use the same signed custom voting
configuration on each observer. Expose only read-only polling routes over
HTTPS. Keep the helper queue and RPC private.

## Switch validators and verify

Stop the original node and start the upgraded binary with the same home and
helper database. The cutoff is the first upgraded block's Unix timestamp
plus 600 seconds. The helper spreads the delayed shares over the first 360
seconds and preserves the original submission times for duplicate detection.

- Check that 272 distinct share nullifiers appear in successful reveal events
  and that the helper has no pending or failed shares before the cutoff.
- Check for the transition from active to tallying in the first block at or
  after the cutoff. The final weights should be 0 for Support and 17 for Oppose.
- Use the original binary's `query vote verify-round` against the local node
  before and after the upgrade. The round ID and public `vote_end_time` must
  match across both checks.
- Leave the polling screens open through finalization, then refresh each
  separately. Check the status, displayed date and results. The public date
  remains the original date even after an early close.
