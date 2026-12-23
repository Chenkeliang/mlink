#!/bin/sh
# Only use trusted backups. Restore to a new detached volume, never the live one.
set -eu
cd "$(dirname "$0")"
archive=${1:?absolute path to memorycore.tar}
case "$archive" in /*) test -r "$archive";; *) exit 1;; esac
base=$(awk '/^FROM /{print $2}' Dockerfile)
volume=$(docker volume create)
echo "Detached recovery volume: $volume"
docker run --rm --network none -i -v "$volume:/restore" --entrypoint tar "$base" -xf - -C /restore < "$archive"
docker run --rm --network none -v "$volume:/restore" --entrypoint node "$base" -e '
const { DatabaseSync } = require("node:sqlite");
const db = new DatabaseSync("/restore/vectors.db", { readOnly:true });
if (db.prepare("PRAGMA quick_check").get().quick_check !== "ok") process.exit(1);
db.close();
console.log("vectors.db quick_check OK");
'
