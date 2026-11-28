#!/usr/bin/env bash
# Cross-package coverage report and gate for emb.
#
# `report` prints per-package statement coverage plus the production total
# (excluding the cmd/* entrypoints and the bench/* harness) and the
# whole-repository total. `gate` additionally enforces coverage-floors.txt:
# a package whose floor is 100 must leave no statement block unexecuted, a
# lower transitional floor compares the exact percentage, and a production
# package with no recorded floor fails.
#
# Blocks in a listed coverage-exclusions.txt file are dropped before totals are
# computed. The only permitted entry is a `main_entry.go` that contains exactly
# one top-level function, `main`; the gate rejects any other entry and any entry
# that matches no profile block.
#
# Run inside `nix develop` (the CGo suites need the ONNX runtime).
set -euo pipefail
cd "$(dirname "$0")/.."

profile=${EMB_COVER_PROFILE:-/tmp/emb-cover.out}
floors=${EMB_COVER_FLOORS:-coverage-floors.txt}
exclusions=${EMB_COVER_EXCLUSIONS:-coverage-exclusions.txt}
module=$(go list -m)

if [ "${EMB_COVER_SKIP:-}" != "1" ]; then
  go test -coverpkg=./... -coverprofile="$profile" -covermode=atomic ./...
fi

# Collapse duplicate profile rows: under -coverpkg every test binary emits every
# block, so a block counts as covered when any row recorded a hit. Blocks in an
# excluded file are dropped entirely.
report() {
  awk -v exfile="$exclusions" -v module="$module" '
    BEGIN {
      while ((getline line < exfile) > 0) {
        if (line ~ /^[[:space:]]*#/ || line ~ /^[[:space:]]*$/) continue;
        ex[module "/" line] = 1;
      }
    }
    NR > 1 {
      split($1, a, ":"); if (a[1] in ex) next;
      blk = a[1] " " a[2];
      n[blk] = $2;
      if (($3 + 0) > (c[blk] + 0)) c[blk] = $3 + 0;
      p = a[1]; sub(/\/[^\/]*$/, "", p); P[blk] = p;
    }
    END {
      for (b in n) {
        p = P[b];
        tot[p] += n[b]; if (c[b] > 0) cov[p] += n[b];
        wtot += n[b]; if (c[b] > 0) wcov += n[b];
        if (p ~ /\/cmd\/|\/bench\//) continue;
        ptot += n[b]; if (c[b] > 0) pcov += n[b];
      }
      for (p in tot) printf "PKG\t%s\t%.1f\t%d\t%d\n", p, 100 * cov[p] / tot[p], cov[p], tot[p];
      printf "TOTAL_PROD\t\t%.1f\t%d\t%d\n", 100 * pcov / ptot, pcov, ptot;
      printf "TOTAL_ALL\t\t%.1f\t%d\t%d\n", 100 * wcov / wtot, wcov, wtot;
    }' "$profile"
}

print_report() {
  report | awk -F'\t' '
    $1 == "PKG" { printf "  %6.1f%%  %6d/%-6d  %s\n", $3, $4, $5, $2 }
    $1 == "TOTAL_PROD" { prod = sprintf("%.1f%% (%d/%d)", $3, $4, $5) }
    $1 == "TOTAL_ALL" { all = sprintf("%.1f%% (%d/%d)", $3, $4, $5) }
    END { printf "\nproduction (no cmd/bench): %s\nwhole repository:          %s\n", prod, all }
  '
}

# uncovered_blocks prints every unexecuted production block whose package is
# named in the given file.
uncovered_blocks() {
  awk -v list="$1" '
    BEGIN { while ((getline line < list) > 0) bad[line] = 1 }
    NR > 1 {
      split($1, a, ":"); f = a[1];
      if (f ~ /\/cmd\/|\/bench\//) next;
      d = f; sub(/\/[^\/]*$/, "", d); if (!(d in bad)) next;
      blk = f " " a[2];
      n[blk] = $2;
      if (($3 + 0) > (c[blk] + 0)) c[blk] = $3 + 0;
    }
    END { for (b in n) if (c[b] == 0) { split(b, q, " "); printf "  %s:%s  %d statement(s)\n", q[1], q[2], n[b] } }
  ' "$profile" | sort
}

# check_exclusions rejects any exclusion that is not a production main_entry.go
# holding exactly one top-level function, or that matches no profile block.
check_exclusions() {
  local fail=0 file funcs rows
  if [ ! -f "$exclusions" ]; then
    echo "✗ missing exclusions file: $exclusions" >&2
    exit 2
  fi
  while IFS= read -r file || [ -n "$file" ]; do
    case "$file" in ''|'#'*) continue ;; esac
    case "$file" in
      cmd/*|bench/*) echo "✗ exclusion outside the production packages: $file"; fail=1; continue ;;
    esac
    if [ "$(basename "$file")" != "main_entry.go" ]; then
      echo "✗ exclusion is not a main_entry.go: $file"; fail=1; continue
    fi
    if [ ! -f "$file" ]; then
      echo "✗ exclusion file missing: $file"; fail=1; continue
    fi
    funcs=$(grep -cE '^func ' "$file" || true)
    if [ "$funcs" != "1" ] || ! grep -qE '^func main\(' "$file"; then
      echo "✗ exclusion must contain exactly one top-level function, main: $file"; fail=1; continue
    fi
    rows=$(awk -v want="$module/$file" 'NR > 1 { split($1, a, ":"); if (a[1] == want) n++ } END { print n + 0 }' "$profile")
    if [ "$rows" = "0" ]; then
      echo "✗ exclusion matches no profile blocks: $file"; fail=1
    fi
  done < "$exclusions"
  [ "$fail" = 0 ]
}

gate() {
  local fails rc=0
  check_exclusions || exit 1
  fails=$(mktemp)
  trap 'rm -f "$fails"' RETURN
  report | awk -F'\t' -v floors="$floors" -v fails="$fails" '
    BEGIN {
      while ((getline line < floors) > 0) {
        if (line ~ /^[[:space:]]*#/ || line == "") continue;
        split(line, f, /[[:space:]]+/);
        floor[f[1]] = f[2];
      }
    }
    $1 == "PKG" || $1 == "TOTAL_PROD" {
      if ($1 == "PKG" && $2 ~ /\/cmd\/|\/bench\//) next;
      p = ($1 == "TOTAL_PROD") ? "TOTAL_PROD" : $2;
      cov = $4 + 0; tot = $5 + 0;
      if (!(p in floor)) { printf "✗ %s: no recorded floor (add it to the floors file)\n", p; fail = 1; next }
      if (floor[p] + 0 >= 100) {
        if (cov != tot) {
          printf "✗ %s: %d/%d statements covered (%d uncovered)\n", p, cov, tot, tot - cov;
          if (p != "TOTAL_PROD") print p >> fails;
          fail = 1;
        } else {
          printf "✓ %s: %d/%d (100%%)\n", p, cov, tot;
        }
        next;
      }
      if (100 * cov / tot < floor[p] + 0) {
        printf "✗ %s: %.2f%% < floor %.1f%%\n", p, 100 * cov / tot, floor[p];
        if (p != "TOTAL_PROD") print p >> fails;
        fail = 1;
      } else {
        printf "✓ %s: %.2f%% (floor %.1f%%)\n", p, 100 * cov / tot, floor[p];
      }
    }
    END { exit fail ? 1 : 0 }' || rc=$?
  if [ "$rc" -ne 0 ]; then
    if [ -s "$fails" ]; then
      echo
      echo "Uncovered production blocks:"
      uncovered_blocks "$fails"
    fi
    return 1
  fi
}

case "${1:-report}" in
  report) print_report ;;
  gate)
    print_report
    echo
    gate
    ;;
  *)
    echo "usage: $0 [report|gate]" >&2
    exit 2
    ;;
esac
