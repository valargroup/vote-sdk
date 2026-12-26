#!/usr/bin/env bash
# Exercise the actual store used by both explorer builds without installing the SPA.
set -euo pipefail
cd "$(dirname "$0")"
revision=$(sed -n 's/^ARG PINGPUB_SHA=//p' Dockerfile)
if [[ ! "$revision" =~ ^[0-9a-f]{40}$ ]] ||
   ! grep -Fq "git checkout $revision" ../../.github/workflows/release.yml; then
  echo "Docker and release builds must pin the same Ping.pub revision" >&2
  exit 1
fi

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
store=src/stores/useBaseStore.ts
mkdir -p "$work/src/stores"
curl -fsSL --retry 2 --max-time 30 \
  "https://raw.githubusercontent.com/ping-pub/explorer/$revision/$store" -o "$work/$store"
patch_file="$PWD/recent-blocks.patch"
(cd "$work" && git apply "$patch_file")
STORE_PATH="$work/$store" node --test recent-blocks.test.mjs
