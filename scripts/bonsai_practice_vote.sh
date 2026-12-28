#!/usr/bin/env bash
# Run a complete Bonsai practice vote on a throwaway three-validator chain.
#
# Everything lives in a temporary folder, listens on 127.0.0.1 only, contacts no outside
# server, and is removed at the end. The keys are made up.
#
# Usage: scripts/bonsai_practice_vote.sh [round length in seconds, 90 by default]
set -euo pipefail

REPO_ROOT="$(cd "$(dirname "$0")/.." && pwd)"
export BONSAI_ROUND_SECONDS="${1:-90}"
export CARGO_HOME="${CARGO_HOME:-$HOME/.cargo}" RUSTUP_HOME="${RUSTUP_HOME:-$HOME/.rustup}"
cd "$REPO_ROOT"

if curl -s -o /dev/null --max-time 2 http://127.0.0.1:1418/; then
    echo "Port 1418 is in use: another local chain is running." >&2
    exit 1
fi

WORK="$(mktemp -d)"
PIDS=()
cleanup() {
    status=$?
    trap - EXIT
    for pid in ${PIDS[@]+"${PIDS[@]}"}; do kill "$pid" 2>/dev/null || true; done
    wait 2>/dev/null || true
    if [ "$status" -eq 0 ]; then rm -rf "$WORK"; else echo "Failed. Logs kept in $WORK" >&2; fi
    exit "$status"
}
trap cleanup EXIT
trap 'exit 130' INT TERM

echo "=== Building ==="
cargo build --release --locked --manifest-path circuits/Cargo.toml --no-default-features --features zakura
mkdir -p "$WORK/bin" "$WORK/home"
cargo build --release --locked --manifest-path e2e-tests/bonsai-prover/Cargo.toml
BONSAI_PROVER="${CARGO_TARGET_DIR:-$PWD/e2e-tests/bonsai-prover/target}/release/bonsai-prover"
export BONSAI_PROVER
go build -tags halo2,redpallas -o "$WORK/bin/svoted" ./cmd/svoted
go build -o "$WORK/bin/create-val-tx" ./scripts/create-val-tx
cargo test --release --locked --manifest-path e2e-tests/Cargo.toml --test bonsai_voting_flow --no-run

export HOME="$WORK/home" PATH="$WORK/bin:$PATH" SVOTE_PIR_URL=disabled
VM_PRIVKEYS="$(openssl rand -hex 32)"
export VM_PRIVKEYS

echo "=== Starting three validators ==="
bash scripts/init_multi.sh > "$WORK/init.log" 2>&1
for i in 1 2 3; do
    config="$HOME/.svoted-val$i/config"
    sed -i.bak -e 's/^disable = false$/disable = true/' \
        -e 's|^config_url = .*|config_url = "http://127.0.0.1:9/"|' \
        -e 's|tcp://0.0.0.0:|tcp://127.0.0.1:|' "$config/app.toml"
    sed -i.bak -e 's|tcp://0.0.0.0:|tcp://127.0.0.1:|' "$config/config.toml"
    svoted start --home "$HOME/.svoted-val$i" > "$WORK/val$i.log" 2>&1 &
    PIDS+=($!)
done

wait_for() {
    for _ in $(seq 1 60); do
        if "$@"; then return 0; fi
        sleep 1
    done
    echo "Timed out: $*" >&2
    return 1
}
API=http://127.0.0.1:1418
ready() { curl -sf "$API/shielded-vote/v1/readiness" > /dev/null; }
bonded() {
    [ "$(curl -sf "$API/cosmos/staking/v1beta1/validators?status=BOND_STATUS_BONDED" | jq '.validators | length')" = "$1" ]
}
wait_for ready
wait_for bonded 1
for i in 2 3; do
    create-val-tx --home "$HOME/.svoted-val$i" --moniker "val$i" --amount 10000000usvote \
        --rpc-url tcp://127.0.0.1:26157 > "$WORK/join$i.log" 2>&1
    wait_for bonded "$i"
done

echo "=== Voting ==="
export SVOTE_API_URL=$API SVOTE_NODE_URL=tcp://127.0.0.1:26157 SVOTE_HOME="$HOME/.svoted-val1"
cargo test --release --locked --manifest-path e2e-tests/Cargo.toml --test bonsai_voting_flow \
    -- --ignored --nocapture
