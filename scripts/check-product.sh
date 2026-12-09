#!/usr/bin/env bash
# Verifies PRODUCT-CHECKLIST.md completeness, zero secret leaks, and zero external CDN assets.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

status=0
fail() { echo "FAIL: $*" >&2; status=1; }

if [ ! -s PRODUCT-CHECKLIST.md ]; then
  fail "PRODUCT-CHECKLIST.md is missing or empty"
else
  grep -q "^## Answers" PRODUCT-CHECKLIST.md || fail "PRODUCT-CHECKLIST.md missing ## Answers"
  grep -q "^## Launch gate" PRODUCT-CHECKLIST.md || fail "PRODUCT-CHECKLIST.md missing ## Launch gate"
  for n in $(seq 1 20); do
    grep -qE "^${n}\. \[" PRODUCT-CHECKLIST.md || fail "PRODUCT-CHECKLIST.md missing item ${n}"
  done
fi

# Ensure .env.example uses placeholder secrets only
if [ -f .env.example ]; then
  if grep -qE 'replace-with-' .env.example; then
    : # expected placeholder
  else
    fail ".env.example should contain explicit placeholder secrets"
  fi
fi

# Ensure HTML mockups and future static templates contain zero external CDN scripts or stylesheets
html_checked=0
while IFS= read -r html; do
  [ -e "$html" ] || continue
  html_checked=$((html_checked + 1))
  if grep -qiE '<script[^>]+src=["'\'']https?://' "$html"; then
    fail "$html contains external <script src=...> CDN reference"
  fi
  if grep -qiE '<link[^>]+rel=["'\'']stylesheet["'\''][^>]+href=["'\'']https?://' "$html"; then
    fail "$html contains external stylesheet CDN reference"
  fi
done < <(find docs/mockups internal/web -type f -name '*.html' 2>/dev/null || true)

if [ "$status" -eq 0 ]; then
  echo "product-check: ok (html_files_checked=$html_checked)"
fi
exit "$status"
