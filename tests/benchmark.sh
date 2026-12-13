#!/bin/sh
set -eu
cd "$(dirname "$0")/.."
mkdir -p .codex
tmp=$(mktemp -d "$PWD/.codex/bench.XXXXXX")
trap 'rm -rf "$tmp"' EXIT
for rev in c46cb2b 378f9d2 HEAD; do
  echo "Testing $rev"
  mkdir "$tmp/$rev"
  git archive "$rev" internal go.mod go.sum > "$tmp/src.tar"
  tar xf "$tmp/src.tar" -C "$tmp/$rev"
  if [ "$rev" = c46cb2b ]; then
    sed 's/s.queryAggregate(context.Background(), /s.querySummaryAggregate(/;s/s.queryTrend(context.Background(), /s.queryTrend(/' tests/history_benchmark.go.txt
  else
    cat tests/history_benchmark.go.txt
  fi > "$tmp/$rev/internal/monitor/history_benchmark_test.go"
  (cd "$tmp/$rev" && go test ./internal/monitor -run '^TestHistoryBenchmark$' -count=1 -v)
done
