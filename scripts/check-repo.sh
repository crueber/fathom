#!/usr/bin/env bash
# Verifies repository baseline files, workflows, dependencies, and hygiene.
set -euo pipefail
cd "$(dirname "${BASH_SOURCE[0]}")/.."

status=0
fail() { echo "FAIL: $*" >&2; status=1; }
need() { [ -s "$1" ] || fail "missing or empty: $1"; }

required_files=(
  README.md
  LICENSE
  NOTICE
  AGENTS.md
  CONTRIBUTING.md
  SECURITY.md
  CHANGELOG.md
  CODE_OF_CONDUCT.md
  PRODUCT-CHECKLIST.md
  Makefile
  .env.example
  .editorconfig
  .gitattributes
  .gitignore
  .dockerignore
  go.mod
  Dockerfile
  docker-compose.yml
  docs/ARCHITECTURE.md
  docs/OPERATIONS.md
  docs/DECISIONS/0001-stack-and-architecture.md
  docs/PLANS/0001-fathom-v35-rewrite.md
  docs/PLANS/0002-ui-design-plan.md
  scripts/check-repo.sh
  scripts/check-product.sh
  scripts/release.sh
)

for f in "${required_files[@]}"; do
  need "$f"
done

# License & attribution checks
grep -q "MIT License" LICENSE || fail "LICENSE is not the MIT text"
grep -q "Christopher Rueber" LICENSE || fail "LICENSE missing Christopher Rueber copyright"
grep -q "Umami Software, Inc." NOTICE || fail "NOTICE missing Umami Software, Inc. attribution"
grep -q "MIT License" NOTICE || fail "NOTICE missing MIT License text"

# AGENTS.md baseline sections
for heading in "## Commands" "## Ask first" "## Invariants" "## Working rules" "## Stop conditions" "## Definition of done" "## Report format"; do
  grep -qF "$heading" AGENTS.md || fail "AGENTS.md missing section: $heading"
done

# Workflow structural + YAML + Makefile target alignment checks
for f in .github/workflows/*.yml .forgejo/workflows/*.yml scripts/publish/*.yml; do
  [ -e "$f" ] || continue
  grep -q "^jobs:" "$f" || fail "$f has no jobs:"
  for key in runs-on timeout-minutes steps; do
    grep -q "^[[:space:]]*$key:" "$f" || fail "$f has no $key:"
  done
  if grep -nE '^[[:space:]]*(-[[:space:]]*)?uses:[[:space:]]*[^#[:space:]]+@v[0-9]+' "$f" >/dev/null 2>&1; then
    fail "$f contains unpinned uses: ...@vN action reference (pin to full commit SHA)"
  fi
  if [[ "$f" == .forgejo/workflows/* ]] && grep -qE '^[[:space:]]*permissions:' "$f"; then
    fail "$f contains permissions: which is unsupported in Forgejo Actions"
  fi
  if command -v python3 >/dev/null 2>&1 && python3 -c "import yaml" >/dev/null 2>&1; then
    python3 -c "import sys, yaml; yaml.safe_load(open(sys.argv[1]))" "$f" || fail "$f failed YAML parse"
  fi
  while IFS= read -r target; do
    if ! grep -qE "^${target}:" Makefile; then
      fail "$f references 'make $target' which is not in Makefile"
    fi
  done < <(grep -oE 'make [a-zA-Z0-9_-]+' "$f" | awk '{print $2}' | sort -u)
done

# CODEOWNERS real-path validation
if [ -f .github/CODEOWNERS ]; then
  while IFS= read -r line; do
    [[ -z "$line" || "$line" =~ ^# ]] && continue
    pattern="${line%% *}"
    [ "$pattern" = "*" ] && continue
    rel="${pattern#/}"
    rel="${rel%/}"
    [ -e "$rel" ] || fail ".github/CODEOWNERS path does not exist: $pattern"
  done < .github/CODEOWNERS
fi

# Direct Go dependency budget (<= 10 direct dependencies)
direct_deps="$(awk '
  /^require[[:space:]]*\(/ { in_req=1; next }
  in_req && /^\)/ { in_req=0; next }
  in_req && $0 !~ /\/\/ indirect/ && NF >= 2 { c++ }
  /^require[[:space:]]+[^ (]+/ && $0 !~ /\/\/ indirect/ { c++ }
  END { print c+0 }
' go.mod)"
if [ "$direct_deps" -gt 10 ]; then
  fail "go.mod direct dependencies ($direct_deps) exceed budget of 10"
fi

# Secret pattern scan across tracked/workspace files (excluding this script's own regex literal)
if grep -rnE --exclude-dir=.git --exclude=check-repo.sh \
  'BEGIN (RSA|EC|OPENSSH|PRIVATE) KEY|ghp_[A-Za-z0-9]{36}|AKIA[0-9A-Z]{16}' . >/dev/null 2>&1; then
  fail "potential secret pattern found in repository"
fi

# Git merge-conflict marker check across source and CI directories (excluding this script)
conflict_dirs=()
for d in cmd internal scripts .github .forgejo; do
  [ -d "$d" ] && conflict_dirs+=("$d")
done
if [ "${#conflict_dirs[@]}" -gt 0 ]; then
  if grep -rnE --exclude=check-repo.sh '^(<<<<<<<|>>>>>>>)|^=======$' "${conflict_dirs[@]}" >/dev/null 2>&1; then
    fail "git merge-conflict marker found in source or workflow files"
  fi
fi

if [ "$status" -eq 0 ]; then
  echo "repo-check: ok (direct_deps=$direct_deps)"
fi
exit "$status"
