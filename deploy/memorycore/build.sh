#!/bin/sh
set -eu
cd "$(dirname "$0")"
root=$(pwd)
base=$(awk '/^FROM /{print $2}' Dockerfile)
case "$base" in agentmemory/memory-core@sha256:*) ;; *) exit 1;; esac
docker image inspect "$base" >/dev/null || docker pull "$base"
tmp=$(mktemp -d "${TMPDIR:-/tmp}/mlink-build.XXXXXXXX")
id=
trap 'if [ -n "$id" ]; then docker rm "$id" >/dev/null; fi; rm -rf "$tmp"' EXIT
id=$(docker create --network none "$base")
cp Dockerfile extraction-failover.mjs patches/LICENSE "$tmp/"
awk '/^--- a\/src\// {print substr($2,3)}' patches/memorycore.patch > "$tmp/paths"
cd "$tmp"
while read -r path; do
  mkdir -p "$(dirname "$path")"
  docker cp "$id:/app/$path" "$path"
done < paths
rm paths
git apply --no-index "$root/patches/memorycore.patch"
shasum -a 256 -c "$root/SHA256SUMS"
docker build --pull=false --network none -t "${1:-mlink-memorycore:candidate}" .
