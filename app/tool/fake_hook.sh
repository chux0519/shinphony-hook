#!/bin/sh
# A stand-in Hook CLI for running the app without Hook (CI smoke runs, UI
# work): canned JSON for the read-only commands the app calls.
if [ "${1:-}" = --state-dir ]; then shift 2; fi
case "$*" in
  "version") echo "0.1.0-dev" ;;
  "build-info") echo '{"sequence":0,"apiVersion":2,"platform":"linux-amd64"}' ;;
  "screen status --json") echo '{"v":1,"installed":false,"running":false,"enabled":false,"permissions":{"screen":false,"input":false},"desktop":"none","ports":[]}' ;;
  "pairings --json") echo '{"pairings":[]}' ;;
  "update --json") echo '{"configured":false,"automatic":false,"installed":0,"last":{"state":"unknown"}}' ;;
  "app status --json") echo '{"installed":false,"platform":"linux-amd64"}' ;;
  *) echo "usage: fake" >&2; exit 1 ;;
esac
