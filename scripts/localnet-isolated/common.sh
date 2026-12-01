#!/usr/bin/env bash
# Shared settings and helpers for the isolated e2e localnet, sourced by the
# other scripts in this directory.
#
# The localnet never touches ~/.svoted*, ~/go/bin or the default ports: its
# binaries, homes, logs and pid files all live under LOCALNET_DIR, and every
# listener is moved off the Cosmos and CometBFT defaults. init.sh reads the
# settings and records them in $LOCALNET_DIR/localnet.env for the other
# scripts; docs/localnet-isolated.md documents each one.

# The scripts that source this file read its variables.
# shellcheck disable=SC2034

set -euo pipefail

LOCALNET_SCRIPT_DIR="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
LOCALNET_REPO_ROOT="$(cd "$LOCALNET_SCRIPT_DIR/../.." && pwd)"

LOCALNET_DIR="${LOCALNET_DIR:-${TMPDIR:-/tmp}/svote-localnet-isolated}"
LOCALNET_DIR="${LOCALNET_DIR%/}"
# Resolve symlinks in the parent (macOS /tmp and $TMPDIR are links into
# /private), so pid checks compare the same path however the caller spelled it.
if [ -d "$(dirname "$LOCALNET_DIR")" ]; then
    LOCALNET_DIR="$(cd "$(dirname "$LOCALNET_DIR")" && pwd -P)/$(basename "$LOCALNET_DIR")"
fi
LOCALNET_BIN_DIR="$LOCALNET_DIR/bin"
LOCALNET_SVOTED="$LOCALNET_BIN_DIR/svoted"
LOCALNET_ENV_FILE="$LOCALNET_DIR/localnet.env"
LOCALNET_MARKER="$LOCALNET_DIR/.svote-localnet-isolated"
LOCALNET_LOG_DIR="$LOCALNET_DIR/logs"
LOCALNET_PID_DIR="$LOCALNET_DIR/pids"
# The one validator's home and pid file.
LOCALNET_HOME="$LOCALNET_DIR/val1"
LOCALNET_PID_FILE="$LOCALNET_PID_DIR/val1.pid"
LOCALNET_DENOM="usvote"

# localnet_log prints one progress line with the localnet prefix.
localnet_log() {
    echo "[localnet-isolated] $*"
}

# localnet_die prints an error and exits non-zero.
localnet_die() {
    echo "[localnet-isolated] ERROR: $*" >&2
    exit 1
}

# localnet_require_safe_dir refuses a LOCALNET_DIR that could hold someone
# else's data: relative paths, /, $HOME, ~/.svoted*, the repository, or an
# existing non-empty directory that this tooling did not create.
localnet_require_safe_dir() {
    case "$LOCALNET_DIR" in
        /*) ;;
        *) localnet_die "LOCALNET_DIR must be an absolute path, got '$LOCALNET_DIR'" ;;
    esac
    case "$LOCALNET_DIR" in
        / | "$HOME" | "$HOME"/.svoted* | "$LOCALNET_REPO_ROOT" | "$LOCALNET_REPO_ROOT"/*)
            localnet_die "refusing LOCALNET_DIR=$LOCALNET_DIR; pick a dedicated directory"
            ;;
    esac
    if [ -d "$LOCALNET_DIR" ] && [ ! -f "$LOCALNET_MARKER" ] \
        && [ -n "$(ls -A "$LOCALNET_DIR" 2>/dev/null)" ]; then
        localnet_die "$LOCALNET_DIR is not empty and was not created by this tooling"
    fi
}

# localnet_load_env loads the settings init.sh recorded, so start, stop and
# env act on the chain that exists rather than on the caller's environment.
localnet_load_env() {
    localnet_require_safe_dir
    [ -f "$LOCALNET_ENV_FILE" ] \
        || localnet_die "no localnet at $LOCALNET_DIR; run make localnet-isolated-init first"
    # shellcheck disable=SC1090
    . "$LOCALNET_ENV_FILE"
}

# localnet_build_tags prints the svoted build tags for the PROXY mode.
localnet_build_tags() {
    if [ "$PROXY" = "1" ]; then
        echo "halo2,redpallas,proxyenabled"
    else
        echo "halo2,redpallas"
    fi
}

# localnet_port_listening reports whether anything listens on TCP PORT.
localnet_port_listening() {
    lsof -nP -iTCP:"$1" -sTCP:LISTEN >/dev/null 2>&1
}

# localnet_pid prints the validator's pid when the process recorded in its
# pid file is still our svoted for our home, and fails otherwise. The
# command-line check keeps a recycled pid from ever naming someone else's
# process.
localnet_pid() {
    local pid command
    [ -f "$LOCALNET_PID_FILE" ] || return 1
    pid="$(cat "$LOCALNET_PID_FILE")"
    case "$pid" in
        '' | *[!0-9]*) return 1 ;;
    esac
    command="$(ps -p "$pid" -o command= 2>/dev/null || true)"
    case "$command" in
        "$LOCALNET_SVOTED start --home $LOCALNET_HOME"*)
            echo "$pid"
            return 0
            ;;
    esac
    return 1
}
