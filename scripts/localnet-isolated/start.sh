#!/usr/bin/env bash
# Starts the isolated localnet's validator in the background, logging to
# $LOCALNET_DIR/logs and recording its pid in $LOCALNET_DIR/pids, and waits
# for blocks. stop.sh stops exactly the process started here.

LOCALNET_SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/localnet-isolated/common.sh
. "$LOCALNET_SCRIPT_DIR/common.sh"
localnet_load_env

if localnet_pid >/dev/null; then
    localnet_die "the localnet in $LOCALNET_DIR is already running"
fi
for port in "$LOCALNET_API_PORT" "$LOCALNET_RPC_PORT" "$LOCALNET_P2P_PORT" \
    "$LOCALNET_ABCI_PORT" "$LOCALNET_PROMETHEUS_PORT" "$LOCALNET_GRPC_PORT" \
    "$LOCALNET_GRPC_WEB_PORT" "$LOCALNET_PPROF_PORT"; do
    if localnet_port_listening "$port"; then
        localnet_die "port $port is already in use; stop its owner or init with other LOCALNET_*_PORT values"
    fi
done

# wait_for_block waits up to SECONDS for the validator to serve a block at or
# above HEIGHT, failing early when its process exits.
wait_for_block() {
    local height="$1" seconds="$2" latest
    for _ in $(seq "$seconds"); do
        latest="$(curl -sf "http://127.0.0.1:$LOCALNET_API_PORT/cosmos/base/tendermint/v1beta1/blocks/latest" 2>/dev/null \
            | jq -r '.block.header.height // empty' 2>/dev/null || true)"
        if [ -n "$latest" ] && [ "$latest" -ge "$height" ]; then
            return 0
        fi
        if ! localnet_pid >/dev/null; then
            tail -n 40 "$LOCALNET_LOG_DIR/val1.log" >&2 || true
            localnet_die "the validator exited; see $LOCALNET_LOG_DIR/val1.log"
        fi
        sleep 1
    done
    localnet_die "the validator served no block at height $height within ${seconds}s"
}

log="$LOCALNET_LOG_DIR/val1.log"
# Unset everything that could point svoted at a live service: Sentry,
# lightwalletd and the production voting config. env execs svoted, so the
# recorded pid is svoted's own.
nohup env -u SENTRY_DSN -u SENTRY_ENVIRONMENT -u SVOTE_LWD_URLS -u SVOTE_ZCASH_NETWORK \
    -u SVOTE_CONFIG_URL -u SVOTE_PRECOMPUTED_BASE_URL -u SVOTE_CONFIG_PR_GITHUB_TOKEN \
    SVOTE_PIR_URL=disabled \
    "$LOCALNET_SVOTED" start --home "$LOCALNET_HOME" </dev/null >>"$log" 2>&1 &
echo "$!" >"$LOCALNET_PID_FILE"
localnet_log "started val1 (pid $!, REST $LOCALNET_API_PORT, RPC $LOCALNET_RPC_PORT, log $log)"

wait_for_block 2 180
localnet_log "running (PROXY=$PROXY). Test env: eval \"\$(LOCALNET_DIR=$LOCALNET_DIR bash $LOCALNET_SCRIPT_DIR/env.sh)\""
