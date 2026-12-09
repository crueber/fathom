#!/usr/bin/env bash
# Re-captures all live Observatory screenshots and the OpenGraph social card into site/img/.
set -euo pipefail

ROOT=$(cd -- "$(dirname -- "${BASH_SOURCE[0]}")/../.." && pwd)
TMPDIR=$(mktemp -d)
trap 'rm -rf "$TMPDIR"' EXIT

if ! command -v obscura >/dev/null 2>&1; then
  if [ -x "$HOME/.local/bin/obscura" ]; then
    export OBSCURA_BIN="$HOME/.local/bin/obscura"
  else
    echo "obscura binary not found in PATH or ~/.local/bin/obscura" >&2
    exit 1
  fi
fi

cd "$ROOT"
node scripts/site/capture.mjs "$TMPDIR" site/img/og.png
python3 scripts/site/encode.py "$TMPDIR" site/img
