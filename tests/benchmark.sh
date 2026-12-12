#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
mkdir -p .codex
tmp=$(mktemp -d "$PWD/.codex/bench.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
for rev in c46cb2b HEAD; do
  echo "Testing $rev"
  mkdir "$tmp/$rev"
  git archive "$rev" internal go.mod go.sum > "$tmp/src.tar"
  tar xf "$tmp/src.tar" -C "$tmp/$rev"
  cp tests/history_benchmark.go.txt "$tmp/$rev/internal/monitor/history_benchmark_test.go"
  if [ "$rev" = c46cb2b ]; then sed "s/s.queryAggregate(/s.querySummaryAggregate(/" tests/history_benchmark.go.txt > "$tmp/$rev/internal/monitor/history_benchmark_test.go"; fi
  (cd "$tmp/$rev" && go test ./internal/monitor -run '^TestHistoryBenchmark$' -count=1 -v)
done
