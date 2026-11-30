#!/usr/bin/env bash
# Fails when a test skipped without an exact, reasoned allowlist entry.
#
# Usage: scripts/check-skips.sh [test-json] [allowlist]
#   test-json  the `go test -json` stream file (default /tmp/emb-test.json; "-" reads stdin)
#   allowlist  "<package> <test> # reason" lines (default .github/skip-allowlist.txt)
#
# The match is exact on both fields: a skip whose name prefixes an allowlisted
# one is not covered, and a package-level skip (empty test) needs its own
# "<package>  # reason" line. Every matched entry is echoed with its reason, so
# the job log shows which fixture was not installed.
set -euo pipefail
cd "$(dirname "$0")/.."

json=${1:-/tmp/emb-test.json}
allowlist=${2:-.github/skip-allowlist.txt}

if [ ! -r "$allowlist" ]; then
  echo "check-skips: allowlist not found: $allowlist" >&2
  exit 2
fi
if [ "$json" = "-" ]; then
  stream=$(cat)
else
  if [ ! -r "$json" ]; then
    echo "check-skips: test JSON not found: $json" >&2
    exit 2
  fi
  stream=$(cat "$json")
fi

skips=$(printf '%s\n' "$stream" \
  | jq -r 'select(.Action == "skip") | "\(.Package)\t\(.Test // "")"' \
  | sort -u)
echo "skipped tests: $(printf '%s\n' "$skips" | grep -c . || true)"

unexpected=0
while IFS=$'\t' read -r pkg test; do
  [ -z "$pkg" ] && continue
  line=$(awk -v pkg="$pkg" -v test="$test" '
    /^[[:space:]]*(#|$)/ { next }
    {
      t = ""
      if (NF >= 2 && $2 !~ /^#/) t = $2
      if ($1 == pkg && t == test) { sub(/^[[:space:]]+/, ""); print; exit }
    }' "$allowlist")
  if [ -z "$line" ]; then
    echo "::error::unexpected skip: $pkg $test (install the fixture or add a reasoned entry to $allowlist)"
    unexpected=1
  else
    echo "allowlisted: $line"
  fi
done <<< "$skips"

exit $unexpected
