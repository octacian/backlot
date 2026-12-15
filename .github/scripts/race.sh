#!/usr/bin/env bash
set -euo pipefail

bash .github/scripts/test-budget.sh --self-test

race() {
  local budget=$1
  shift
  # External CLI sources are invisible to the parent test's result cache.
  go test -race -count=1 -timeout=30m "$@" 2>&1 | bash .github/scripts/test-budget.sh "$budget"
}

# Separate processes isolate environment changes and test-owned subprocesses.
# Join both even on failure so each fixture can finish authenticated cleanup.
daemon_pair() {
  local pid status=0
  race 150 -run "$1" ./internal/daemon &
  pid=$!
  race 150 "$2" "$3" ./internal/daemon || status=$?
  wait "$pid" || status=$?
  return "$status"
}

# Keep subtests together. The complement includes new tests, fuzz seeds and
# examples without a second inventory. Six groups share the 900s daemon budget.
native='^TestNativeRuntime$'
bulk='^TestB'
discovery='^Test([AD]|NativeSurvivorAcknowledgementRuntime$)'
logs='^Test[ELM]'
scenes='^Test[ST]'
case "${1:-all}" in
  all) race 900 ./... ;;
  packages)
    daemon=$(go list -race ./internal/daemon)
    packages=$(go list -race ./... | grep -Fvx "$daemon")
    # Go import paths contain no whitespace or shell glob characters.
    # shellcheck disable=SC2086
    race 900 $packages
    ;;
  native) daemon_pair "$native" -run "$bulk" ;;
  lifecycle) daemon_pair "$discovery" -run "$logs" ;;
  remaining) daemon_pair "$scenes" -skip "$native|$bulk|$discovery|$logs|$scenes" ;;
  *) echo "unknown race shard: $1" >&2; exit 2 ;;
esac
