#!/usr/bin/env bash
# Fail when total Go statement coverage is below the required minimum.
# Usage: coverage-gate.sh coverage.out [minimum-percent]
set -euo pipefail

profile="${1:?coverage profile required}"
minimum="${2:-${COVERAGE_MIN:-90}}"

total=$(go tool cover -func="$profile" | awk '/^total:/ { sub(/%/, "", $NF); print $NF }')
if [ -z "$total" ]; then
  echo "Could not read total coverage from $profile" >&2
  exit 1
fi

if awk -v t="$total" -v m="$minimum" 'BEGIN { exit !(t + 0 < m + 0) }'; then
  echo "Go test coverage is ${total}%, below the required ${minimum}%." >&2
  echo "Add tests for the uncovered code listed above, then run: go test -coverprofile=coverage.out ./..." >&2
  exit 1
fi
echo "Go test coverage is ${total}% (minimum ${minimum}%)."
