# Isolated e2e localnet

`scripts/localnet-isolated/` runs a one-validator chain for the Rust e2e tests (`e2e-tests/`) that cannot collide with your own. The binary, home, logs and pid file live under one directory, every listener is on a non-default loopback port, and nothing is installed into `~/go/bin` or written to `~/.svoted*`. A chain from `make init` or `make init-multi` can run beside it.

## Quick start

```bash
make localnet-isolated-init     # build svoted into $LOCALNET_DIR/bin, write genesis
make localnet-isolated-start    # run in the background, wait for blocks
make localnet-isolated-stop
```

- `PROXY=1 make localnet-isolated-init` builds svoted with `-tags proxyenabled`, which opens the proxy delegation gate (`x/vote/types/proxy_delegation_gate_enabled.go`; see [Proxy localnet](#proxy-localnet)). Production builds never set the tag.
- To run a test, load the environment the tests read: `eval "$(make -s localnet-isolated-env)"`, then `cargo test --release --manifest-path e2e-tests/Cargo.toml --test atomic_delegate_cast -- --ignored --nocapture`. `round_activation` asserts a three-validator ceremony, so it needs `make init-multi` instead.

`init` refuses to run while the localnet runs and wipes everything under `LOCALNET_DIR` except `bin/`. `stop` signals only pids whose command line is this localnet's svoted for this localnet's home.

## Variables

`init` reads these and records them in `$LOCALNET_DIR/localnet.env`; `start`, `stop` and `env` act on the recorded values, so only `LOCALNET_DIR` has to be repeated.

| Variable | Default | Meaning |
|---|---|---|
| `LOCALNET_DIR` | `${TMPDIR:-/tmp}/svote-localnet-isolated` | Root for `bin/`, the `val1/` home, `logs/` and `pids/`. Must be absolute; `$HOME`, `~/.svoted*` and the repository are refused |
| `PROXY` | `0` | `1` builds with `-tags proxyenabled` |
| `LOCALNET_CHAIN_ID` | `svote-1` | Chain id; the e2e tests read it as `SVOTE_CHAIN_ID` |
| `LOCALNET_API_PORT` | `21317` | val1 REST API, which also serves the helper |
| `LOCALNET_RPC_PORT` | `36657` | val1 CometBFT RPC |
| `LOCALNET_P2P_PORT` | `36656` | val1 CometBFT P2P |
| `LOCALNET_ABCI_PORT` | `36658` | val1 CometBFT `proxy_app` |
| `LOCALNET_PROMETHEUS_PORT` | `36660` | val1 CometBFT Prometheus listener (off unless enabled) |
| `LOCALNET_GRPC_PORT` | `19090` | val1 gRPC |
| `LOCALNET_GRPC_WEB_PORT` | `19091` | val1 gRPC-web, used only if `app.toml` has a separate gRPC-web address |
| `LOCALNET_PPROF_PORT` | `16060` | val1 pprof |
| `LOCALNET_SKIP_BUILD` | `0` | `1` reuses `bin/` from an earlier init of the same `PROXY` mode |
| `VM_PRIVKEYS` | generated | Vote-manager keys, as in `scripts/init.sh`. When unset, `init` generates one into `$LOCALNET_DIR/vm_privkeys`, or two with `PROXY=1`, since a proxy coordinator action needs two approvals |
| `SVOTE_HELPER_API_TOKEN` | empty | Helper `api_token`, as in `scripts/init.sh` |
| `SVOTE_HELPER_EXPOSE_QUEUE_STATUS` | `true` | Helper `expose_queue_status`. `scripts/init.sh` defaults to `false`; `voter_throughput` polls it |
| `SVOTE_HELPER_MAX_CONCURRENT_PROOFS_V3` | `2` | Helper proof workers, as in `scripts/init.sh` |

`make localnet-isolated-env` prints the variables the tests read: `SVOTE_API_URL`, `HELPER_SERVER_URL`, `SVOTE_NODE_URL`, `SVOTE_HOME`, `SVOTE_PALLAS_PK_PATH`, `SVOTE_CHAIN_ID`, `VM_PRIVKEYS`, `HELPER_API_TOKEN`, and a `PATH` with `$LOCALNET_DIR/bin` first, because the tests run `svoted` to sign.

## What init sets up

Genesis follows `scripts/init.sh`: vote managers from `VM_PRIVKEYS` as auth-only accounts, the `vote_funding` pool, the validator's Pallas key in vote genesis, the staking and slashing patches, the per-round EA key path (`ea_sk_path`), and the `[helper]` and `[ui]` sections. The validator stakes 10,000,000 usvote, as that script does.

On top of that, for isolation:

- every listener binds to 127.0.0.1 on the ports above, and `[vote] comet_rpc` and `[helper] chain_api_port` point at this node, since their defaults would reach a chain on 26657 and 1317;
- PEX is off;
- `[admin]` stays disabled and its `config_url` points at a closed loopback port;
- `start` launches svoted with `SVOTE_PIR_URL=disabled` and without `SENTRY_DSN`, `SVOTE_LWD_URLS`, `SVOTE_ZCASH_NETWORK` or `SVOTE_CONFIG_URL`, so no live service is contacted.

## Proxy localnet

`PROXY=1 make localnet-isolated-init` builds svoted with the proxy delegation gate open. Other repos' end-to-end tests run against it; this repo's own proxy flow is `make test-proxy-e2e`, which needs no localnet. A proxy round and a delegate registration each need two vote-manager approvals, so `PROXY=1` generates two `VM_PRIVKEYS`. Genesis is the same in both modes.
