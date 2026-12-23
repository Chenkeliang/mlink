"""Replace an existing local standalone MemoryCore. No secret files are generated."""
import argparse
import datetime
import json
import os
from pathlib import Path
import subprocess
import tarfile
import time

ROOT = Path(__file__).resolve().parent
NAME = "tdai-memory-core"
VOLUME = NAME + "-data"
NETWORK = "tdai-memory-stack"
PORT = "8420"
HOOK = "/data/config/extraction-failover.mjs"
STATUS = """
const r = await fetch("http://127.0.0.1:8420/v2/pipeline/status", {
  method:"POST", headers:{"x-tdai-service-id":"default", "content-type":"application/json",
    authorization:"Bearer " + process.env.TDAI_GATEWAY_API_KEY}, body:"{}",
  signal:AbortSignal.timeout(5000)
});
const j = await r.json();
if (!r.ok || j.code !== 0) process.exit(1);
if (process.argv[1] === "idle" && !["l1","l2","l3"].every(k => j.data[k].idle)) process.exit(2);
"""


def docker(*args, **kwargs):
    return subprocess.check_output(["docker", *args], **kwargs).decode().strip()


def inspect(name):
    return json.loads(docker("container", "inspect", name))[0]


def validate(container):
    host = container["HostConfig"]
    mounts = {m["Destination"]: m for m in container["Mounts"]}
    expected = {"/data/config/tdai-gateway.yaml", "/data/config/extraction-failover.json"}
    volume = mounts.pop("/data/tdai-memory")
    hook = mounts.pop(HOOK, None)
    env = dict(item.split("=", 1) for item in container["Config"]["Env"])
    if HOOK in env.get("NODE_OPTIONS", ""):
        raise SystemExit("Legacy hook in NODE_OPTIONS")
    if HOOK in container["Config"]["Cmd"] and not hook:
        raise SystemExit("Legacy hook mount missing")
    if hook and (hook["RW"] or not Path(hook["Source"]).is_file()):
        raise SystemExit("Invalid legacy hook")
    if (volume["Name"] != VOLUME or not volume["RW"] or set(mounts) != expected
            or any(m["Type"] != "bind" or m["RW"] for m in mounts.values())
            or host["NetworkMode"] != NETWORK
            or host["PortBindings"] != {"8420/tcp": [{"HostIp":"127.0.0.1", "HostPort":PORT}]}
            or container["Config"]["Labels"].get("dev.mlink.component") != "memory-core"):
        raise SystemExit("Unexpected standalone layout")
    return mounts


def wait_healthy(cid):
    for _ in range(90):
        state = inspect(cid)["State"]
        if not state["Running"]:
            break
        if state["Health"]["Status"] == "healthy":
            docker("exec", cid, "node", "--input-type=module", "-e", STATUS)
            return
        time.sleep(1)
    raise RuntimeError("MemoryCore startup failed")


def create(old, image, name, mounts):
    env = dict(item.split("=", 1) for item in old["Config"]["Env"])
    args = ["create", "--name", name, "--network", NETWORK, "--restart", "unless-stopped",
            "--shm-size", str(old["HostConfig"]["ShmSize"]), "-p", "127.0.0.1:8420:8420",
            "--log-opt", "max-size=20m", "--log-opt", "max-file=5",
            "-v", VOLUME + ":/data/tdai-memory"]
    for dest, m in mounts.items():
        args.extend(["-v", m["Source"] + ":" + dest + ":ro"])
    child = os.environ.copy()
    for key in ("TDAI_GATEWAY_API_KEY", "TDAI_GATEWAY_CONFIG", "TDAI_GATEWAY_HOST",
                "TDAI_GATEWAY_PORT", "TDAI_DATA_DIR", "TDAI_EXTRACTION_FAILOVER_CONFIG", "NODE_OPTIONS"):
        child[key] = env[key]
        args.extend(["-e", key])
    return docker(*args, image, env=child)


def backup(cid, path):
    with path.open("xb") as f:
        subprocess.run(["docker", "cp", cid + ":/data/tdai-memory/.", "-"], stdout=f, check=True)
    with tarfile.open(path) as tar:
        if not any(m.name.lstrip("./") == "vectors.db" and m.size for m in tar.getmembers()):
            raise RuntimeError("Backup missing vectors.db")


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    target = parser.add_mutually_exclusive_group(required=True)
    target.add_argument("--backup-only", action="store_true")
    target.add_argument("--image")
    target.add_argument("--rollback", help="previous stopped container name")
    parser.add_argument("--apply", type=Path, metavar="NEW_BACKUP_DIR")
    args = parser.parse_args()
    old = inspect(NAME)
    cid = old["Id"]
    mounts = validate(old)
    if docker("ps", "-q", "--no-trunc", "--filter", "volume=" + VOLUME) != cid:
        raise SystemExit("Expected one active volume owner")
    if args.image:
        image = docker("image", "inspect", "-f", "{{.Id}}", args.image)
        subprocess.run([ROOT / "test.sh", image], check=True)
        if old["Image"] == image:
            wait_healthy(cid)
            print("Already active")
            return
    elif args.rollback:
        prior = inspect(args.rollback)
        if (not args.rollback.startswith(NAME + "-rollback-") or prior["State"]["Running"]
                or validate(prior) != mounts):
            raise SystemExit("Unexpected rollback target")
    docker("exec", cid, "node", "--input-type=module", "-e", STATUS, "idle")
    stamp = datetime.datetime.now().strftime("%Y%m%d-%H%M%S")
    previous = NAME + "-rollback-" + stamp
    print("Target:", NAME, "volume:", VOLUME, "previous:", previous, flush=True)
    if not args.apply:
        print("Preview only")
        return
    os.umask(0o077)
    folder = args.apply.resolve()
    folder.mkdir(mode=0o700, parents=True, exist_ok=False)
    if args.backup_only:
        try:
            docker("stop", "-t", "45", cid)
            backup(cid, folder / "memorycore.tar")
        finally:
            docker("start", cid)
            wait_healthy(cid)
        print("Backup complete")
        return
    next_id = create(old, image, NAME + "-candidate-" + stamp, mounts) if args.image else prior["Id"]
    docker("exec", cid, "node", "--input-type=module", "-e", STATUS, "idle")
    try:
        docker("stop", "-t", "45", cid)
        backup(cid, folder / "memorycore.tar")
        docker("rename", cid, previous)
        docker("rename", next_id, NAME)
        docker("start", next_id)
        wait_healthy(next_id)
    except BaseException:
        if inspect(next_id)["State"]["Running"]:
            docker("stop", "-t", "45", next_id)
        if inspect(next_id)["Name"] == "/" + NAME:
            docker("rename", next_id, args.rollback or NAME + "-failed-" + stamp)
        if inspect(cid)["Name"] != "/" + NAME:
            docker("rename", cid, NAME)
        docker("start", cid)
        wait_healthy(cid)
        raise
    print("Healthy. Roll back with --rollback", previous, "and a fresh --apply directory")


if __name__ == "__main__":
    main()
