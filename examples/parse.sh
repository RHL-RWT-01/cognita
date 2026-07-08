#!/usr/bin/env sh
# Parse a document against a running Cognita server and pretty-print results.
#
# Usage: ./examples/parse.sh path/to/document.pdf [server]
set -eu

FILE="${1:?usage: parse.sh <file> [server]}"
SERVER="${2:-http://localhost:8080}"

echo "==> Full response (IR + markdown + text + metadata)"
curl -sf -F "file=@${FILE}" "${SERVER}/v1/parse" | head -c 2000
echo

echo "==> Markdown only"
curl -sf -F "file=@${FILE}" "${SERVER}/v1/parse?include=markdown" \
  | python3 -c 'import json,sys; print(json.load(sys.stdin)["markdown"])'
