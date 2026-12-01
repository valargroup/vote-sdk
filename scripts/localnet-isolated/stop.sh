#!/usr/bin/env bash
# Stops the validator start.sh launched for this localnet. Only a pid whose
# command line is our svoted for our home is signalled, so a recycled pid or
# any other svoted on the machine is never touched. Chain state is kept;
# init.sh wipes it.

LOCALNET_SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
# shellcheck source=scripts/localnet-isolated/common.sh
. "$LOCALNET_SCRIPT_DIR/common.sh"
localnet_load_env

if pid="$(localnet_pid)"; then
    localnet_log "stopping val1 (pid $pid)"
    kill -TERM "$pid" 2>/dev/null || true
    for _ in $(seq 30); do
        localnet_pid >/dev/null || break
        sleep 1
    done
    if localnet_pid >/dev/null; then
        localnet_log "val1 ignored SIGTERM for 30s; sending SIGKILL"
        kill -KILL "$pid" 2>/dev/null || true
        sleep 1
    fi
elif [ -f "$LOCALNET_PID_FILE" ]; then
    localnet_log "val1 is not running (stale pid file)"
fi
rm -f "$LOCALNET_PID_FILE"
localnet_log "stopped"
