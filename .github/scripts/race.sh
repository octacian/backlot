#!/usr/bin/env bash
# Balance the longest daemon tests without splitting their subtests. Use the
# same expressions across packages so all tests, fuzz seeds and examples
# outside those groups automatically run in the remaining shard.
set -euo pipefail

native='^Test(Native|D)'
bulk='^Test([A-C]|MCP)'
# Divide the existing 900-second package budget among the three CI runners.
budget=300
case "${1:-all}" in
  all)       set --; budget=900 ;;
  native)    set -- -run "$native" ;;
  bulk)      set -- -run "$bulk" ;;
  remaining) set -- -skip "$native|$bulk" ;;
  *) echo "unknown race shard: $1" >&2; exit 2 ;;
esac

bash .github/scripts/test-budget.sh --self-test

# External CLI sources are invisible to the parent test's result cache.
go test -race -count=1 -timeout=30m "$@" ./... 2>&1 | bash .github/scripts/test-budget.sh "$budget"
