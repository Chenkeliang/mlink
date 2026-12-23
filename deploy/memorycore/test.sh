#!/bin/sh
set -eu
cd "$(dirname "$0")"
image=$(docker image inspect -f '{{.Id}}' "${1:-mlink-memorycore:candidate}")
docker run --rm -i --network none --entrypoint sha256sum "$image" -c - < SHA256SUMS
docker run --rm -i --network none --entrypoint node "$image" --import tsx --input-type=module < tests/offline.mjs
