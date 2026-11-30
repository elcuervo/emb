#!/usr/bin/env bash
# Self-test for the coverage gate's block check.
#
# A package can display 99.99% as 100.0% after rounding; a percentage-only gate
# would pass it. This plants exactly that shape in a synthetic profile and
# asserts the gate fails and names the block, then checks the clean pass and the
# two exclusion rejections. No Go test run and no network.
set -euo pipefail
cd "$(dirname "$0")/.."

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
profile="$tmp/profile"
floors="$tmp/floors"
exclusions="$tmp/exclusions"

cat > "$floors" <<'EOF'
TOTAL_PROD	100
github.com/elcuervo/emb/internal/fake	100
EOF
: > "$exclusions"

gate() {
  EMB_COVER_SKIP=1 EMB_COVER_PROFILE="$profile" EMB_COVER_FLOORS="$floors" \
    EMB_COVER_EXCLUSIONS="$exclusions" bash scripts/coverage.sh gate
}

fail() {
  echo "coverage-selftest: $1" >&2
  exit 1
}

# 9,999 of 10,000 statements is 99.99%, which the report rounds to 100.0%.
cat > "$profile" <<'EOF'
mode: atomic
github.com/elcuervo/emb/internal/fake/fake.go:1.1,1.2 1 0
github.com/elcuervo/emb/internal/fake/fake.go:2.1,2.2 9999 1
EOF
rounded=$(awk 'NR > 1 { tot += $2; if ($3 > 0) cov += $2 } END { printf "%.1f", 100 * cov / tot }' "$profile")
[ "$rounded" = "100.0" ] || fail "fixture no longer rounds to 100.0 (got $rounded)"
if out=$(gate 2>&1); then
  fail "gate passed a package with an uncovered block"
fi
grep -q '100.0%' <<<"$out" || fail "report did not round the percentage to 100.0"
grep -q '9999/10000 statements covered (1 uncovered)' <<<"$out" || fail "gate did not report the uncovered count"
grep -q 'fake.go:1.1,1.2' <<<"$out" || fail "gate did not name the uncovered block"

# Fully covered: passes.
cat > "$profile" <<'EOF'
mode: atomic
github.com/elcuervo/emb/internal/fake/fake.go:1.1,1.2 1 1
github.com/elcuervo/emb/internal/fake/fake.go:2.1,2.2 9999 1
EOF
gate >/dev/null 2>&1 || fail "gate failed a fully covered package"

# A stale exclusion matches no block: fails.
echo 'website/repl/main_entry.go' > "$exclusions"
if gate >/dev/null 2>&1; then fail "gate accepted an exclusion that matches no block"; fi

# An exclusion outside a main_entry.go: fails.
echo 'internal/emoji/vocab.go' > "$exclusions"
if gate >/dev/null 2>&1; then fail "gate accepted a non-main_entry.go exclusion"; fi

echo "coverage-selftest: ok"
