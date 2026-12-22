#!/usr/bin/env bash
# Runs one shard of the integration suite: usage integration-shard.sh <index> <count>.
# The top-level Test functions of server/integration are taken in name order and
# dealt round-robin, so <count> jobs together run every test exactly once. Each
# shard boots its own server on a fresh database (TestMain), as a full run does.
set -euo pipefail
index=$1
count=$2
cd "$(dirname "$0")/../../server"
tests=$(grep -ho '^func Test[A-Za-z0-9_]*(t \*testing\.T)' integration/*_test.go \
  | sed -E 's/^func (Test[A-Za-z0-9_]*).*/\1/' | sort -u \
  | awk -v n="$count" -v i="$index" '(NR - 1) % n == i')
if [ -z "$tests" ]; then
  echo "shard $index of $count has no tests" >&2
  exit 1
fi
echo "shard $index of $count: $(echo "$tests" | wc -l) tests"
go test -tags=integration -count=1 -run "^($(echo "$tests" | paste -sd '|'))\$" ./integration/...
