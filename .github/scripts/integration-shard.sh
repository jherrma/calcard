#!/usr/bin/env bash
# Runs one shard of the integration suite: usage integration-shard.sh <index> <count>.
# The top-level Test functions of every package under server/integration (as
# `go test -list` reports them, so any signature or sub-package counts) are
# taken in name order and dealt round-robin, so <count> jobs together run every
# test exactly once. Each shard boots its own server on a fresh database
# (TestMain), as a full run does.
set -euo pipefail
export LC_ALL=C # the same sort order locally as on the runner
index=$1
count=$2
cd "$(dirname "$0")/../../server"
# A failing build fails here (set -e); TestMain's log lines are filtered out.
listed=$(go test -tags=integration -list '^Test' ./integration/...)
all=$(echo "$listed" | grep -E '^Test[A-Za-z0-9_]*$' | sort -u || true)
if [ -z "$all" ]; then
  echo "go test -list found no integration tests" >&2
  exit 1
fi
tests=$(echo "$all" | awk -v n="$count" -v i="$index" '(NR - 1) % n == i')
if [ -z "$tests" ]; then
  echo "shard $index of $count has no tests" >&2
  exit 1
fi
echo "shard $index of $count: $(echo "$tests" | wc -l) of $(echo "$all" | wc -l) tests"
go test -tags=integration -count=1 -run "^($(echo "$tests" | paste -sd '|'))\$" ./integration/...
