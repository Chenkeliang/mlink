# Standalone MemoryCore overlay

This directory packages the MemoryCore provider customization for an existing local Docker installation. The MLink binary has no new runtime dependencies. The hook only handles MemoryCore extraction traffic. Agent chat configuration stays untouched.

## Build and test

Run in this directory on the Docker host with Docker, Git, shasum and Python 3.10+. Use a trusted local daemon and trusted images. Set TMPDIR to a private, writable scratch directory outside any checkout.

```sh
./build.sh mlink-memorycore:candidate
./test.sh mlink-memorycore:candidate
python3 deploy.py --image mlink-memorycore:candidate
```

The build script extracts only the needed files from the pinned upstream image, applies the MIT-licensed source patch, checks the resulting hashes and assembles a minimal build context. Use the script to prepare the Dockerfile inputs. No gateway config or data goes into the image. For an upstream upgrade, review the source changes, rebase the patch and regenerate SHA256SUMS only after reviewing the result. Repeat the offline tests and rehearse rollback with a disposable volume.

The patch preserves Shanghai extraction windows, L1 extraction safeguards, incremental L2 updates, skill scheduling and per-profile L3 summaries. The batch limit is 96,000 UTF-8 bytes. The scoped metadata cache supports resume. Only a successful final merge can advance the profile checkpoint. Watch the persona-digest saved, reused and ready log entries. The hook uses the existing local failover settings.

## Replace a running instance

This targets tdai-memory-core on tdai-memory-stack with the tdai-memory-core-data volume, loopback port 8420, read-only gateway YAML and extraction failover JSON under /data/config. These two files and gateway credentials must already exist on the host. Keep the old hook file available for rollback. Review nonstandard Docker settings separately. This tool reproduces the local standalone layout, including the existing shared memory size, unless-stopped policy and 5 × 20 MB logs.

Choose a quiet window. Pause new submissions if necessary. The preflight checks the three pipeline queues but cannot prevent incoming writes. A cold backup and restart temporarily interrupt memory access. Use a new private directory outside the repository for every operation.

```sh
python3 deploy.py --image mlink-memorycore:candidate --apply "$BACKUP_ROOT/rollout"
python3 deploy.py --rollback "$PREVIOUS_CONTAINER"
python3 deploy.py --rollback "$PREVIOUS_CONTAINER" --apply "$BACKUP_ROOT/revert"
```

Use the previous container name printed by the successful rollout. The deployment starts the replacement only after stopping the old container. Startup or health failure triggers a rollback attempt. Check Docker health, MLink connectivity and scoped recall after changing versions. Both versions use the same volume. Never start them together. Rollback preserves subsequent writes and requires compatible storage schemas.

## Backup and recovery

MLink's built-in installer, uninstaller and workspace snapshot checks recognize pinned official images only. Manage this custom instance here. A reachable provider continues serving MLink over the existing API. If stopped, start it with `docker start tdai-memory-core`.

```sh
python3 deploy.py --backup-only --apply "$BACKUP_ROOT/cold"
./restore-check.sh "$BACKUP_ROOT/cold/memorycore.tar"
```

The archive contains private MemoryCore data only. Secure the host configs and credentials separately. The restore check extracts a trusted archive into a new detached volume and runs SQLite quick_check on vectors.db. It prints the volume name and leaves it detached for inspection. It never changes the live volume. Remove the detached copy after validation if recovery is unnecessary. Verify schemas and stop writers before any manual volume replacement.
